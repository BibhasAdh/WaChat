#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::io::{BufRead, BufReader, Write};
use std::path::PathBuf;
use std::process::{Child, ChildStdin, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Mutex;
use tauri::menu::{Menu, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Emitter, Manager, PhysicalPosition, PhysicalSize, RunEvent, State, WebviewUrl, WebviewWindowBuilder, WindowEvent};

#[cfg(windows)]
use std::os::windows::process::CommandExt;

/// State of the custom notification popup window.
struct Toast {
    ready: AtomicBool,           // the popup page has loaded and listens for cards
    queue: Mutex<Vec<String>>,   // cards waiting for it to load
    corner: Mutex<String>,       // "br", "tr", "bl" or "tl"
}

struct Core {
    stdin: Mutex<Option<ChildStdin>>,
    child: Mutex<Option<Child>>,
}

/// Locate the sidecar: next to the app exe in release, ../../core in dev.
fn core_path() -> PathBuf {
    let exe = std::env::current_exe().unwrap_or_default();
    let dir = exe.parent().map(|p| p.to_path_buf()).unwrap_or_default();
    let beside = dir.join("wachat-core.exe");
    if beside.exists() {
        return beside;
    }
    // dev: target/debug/wachat.exe -> app/src-tauri/target/debug -> repo/core
    for up in dir.ancestors() {
        let cand = up.join("core").join("wachat-core.exe");
        if cand.exists() {
            return cand;
        }
    }
    beside
}

/// Forward one JSON line from the webview to the sidecar's stdin.
#[tauri::command]
fn core_send(line: String, core: State<Core>) -> Result<(), String> {
    let mut guard = core.stdin.lock().unwrap();
    let stdin = guard.as_mut().ok_or("core not running")?;
    writeln!(stdin, "{}", line).map_err(|e| e.to_string())?;
    stdin.flush().map_err(|e| e.to_string())
}

/// Reflect the unread total in the window title and tray tooltip.
#[tauri::command]
fn set_unread(count: u32, app: AppHandle) {
    let title = if count > 0 { format!("WaChat ({count})") } else { "WaChat".to_string() };
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.set_title(&title);
    }
    if let Some(t) = app.tray_by_id("main") {
        let _ = t.set_tooltip(Some(title));
    }
}

/// Whether the close button hides the window to the tray (true) or quits the app (false).
static CLOSE_HIDES: AtomicBool = AtomicBool::new(true);

#[tauri::command]
fn set_close_hides(hide: bool) {
    CLOSE_HIDES.store(hide, Ordering::Relaxed);
}

/// Start with Windows: an entry in the "Run" list of this Windows account, which opens the app straight to the tray.
#[cfg(windows)]
mod autostart {
    use windows::core::{w, HSTRING, PCWSTR};
    use windows::Win32::Foundation::{ERROR_FILE_NOT_FOUND, ERROR_SUCCESS};
    use windows::Win32::System::Registry::{RegDeleteKeyValueW, RegGetValueW, RegSetKeyValueW, HKEY_CURRENT_USER, REG_SZ, RRF_RT_REG_SZ};

    const RUN: PCWSTR = w!("Software\\Microsoft\\Windows\\CurrentVersion\\Run");
    const NAME: PCWSTR = w!("WaChat");

    pub fn get() -> bool {
        unsafe { RegGetValueW(HKEY_CURRENT_USER, RUN, NAME, RRF_RT_REG_SZ, None, None, None) == ERROR_SUCCESS }
    }

    pub fn set(on: bool) -> Result<(), String> {
        let result = if on {
            let exe = std::env::current_exe().map_err(|e| e.to_string())?;
            let line: Vec<u16> = HSTRING::from(format!("\"{}\" {}", exe.display(), super::HIDDEN)).iter().copied().chain([0]).collect();
            unsafe { RegSetKeyValueW(HKEY_CURRENT_USER, RUN, NAME, REG_SZ.0, Some(line.as_ptr().cast()), (line.len() * 2) as u32) }
        } else {
            match unsafe { RegDeleteKeyValueW(HKEY_CURRENT_USER, RUN, NAME) } {
                ERROR_FILE_NOT_FOUND => ERROR_SUCCESS,
                other => other,
            }
        };
        result.ok().map_err(|e| e.message())
    }
}

/// Pictures of a screen, for sending a screenshot. The app's own window is left out, so it does not have to move away.
#[cfg(windows)]
mod screenshot {
    use windows::Win32::Foundation::HWND;
    use windows::Win32::Graphics::Gdi::*;
    use windows::Win32::UI::WindowsAndMessaging::{SetWindowDisplayAffinity, WDA_EXCLUDEFROMCAPTURE, WDA_NONE};

    /// The rectangle as a BMP file.
    pub fn take(own: HWND, x: i32, y: i32, w: i32, h: i32) -> Result<Vec<u8>, String> {
        unsafe {
            let hidden = SetWindowDisplayAffinity(own, WDA_EXCLUDEFROMCAPTURE).is_ok();
            std::thread::sleep(std::time::Duration::from_millis(150)); // until Windows has drawn the screen without it
            let result = copy(x, y, w, h);
            if hidden {
                let _ = SetWindowDisplayAffinity(own, WDA_NONE);
            }
            result
        }
    }

    unsafe fn copy(x: i32, y: i32, w: i32, h: i32) -> Result<Vec<u8>, String> {
        const HEAD: usize = 54; // the two headers of a BMP file
        let (row, screen) = ((w as usize * 3).div_ceil(4) * 4, GetDC(None));
        if w <= 0 || h <= 0 || screen.is_invalid() {
            return Err("the screen cannot be read".into());
        }
        let size = row * h as usize;
        let memory = CreateCompatibleDC(Some(screen));
        let bitmap = CreateCompatibleBitmap(screen, w, h);
        let old = SelectObject(memory, bitmap.into());
        let copied = BitBlt(memory, 0, 0, w, h, Some(screen), x, y, SRCCOPY | CAPTUREBLT);
        SelectObject(memory, old);
        let mut info = BITMAPINFO {
            bmiHeader: BITMAPINFOHEADER { biSize: 40, biWidth: w, biHeight: h, biPlanes: 1, biBitCount: 24, biCompression: BI_RGB.0, ..Default::default() },
            ..Default::default()
        };
        let mut out = vec![0u8; HEAD + size];
        let lines = GetDIBits(memory, bitmap, 0, h as u32, Some(out[HEAD..].as_mut_ptr().cast()), &mut info, DIB_RGB_COLORS);
        let _ = DeleteObject(bitmap.into());
        let _ = DeleteDC(memory);
        ReleaseDC(None, screen);
        copied.map_err(|e| e.message())?;
        if lines != h {
            return Err("the screen cannot be read".into());
        }
        out[..2].copy_from_slice(b"BM");
        for (at, value) in [(2, (HEAD + size) as u32), (10, HEAD as u32), (14, 40), (18, w as u32), (22, h as u32), (26, 1 | 24 << 16)] {
            out[at..at + 4].copy_from_slice(&value.to_le_bytes());
        }
        Ok(out)
    }
}

/// The screens, as [width, height], and which one the window is on.
#[tauri::command]
fn screens(window: tauri::WebviewWindow) -> Result<(Vec<(u32, u32)>, usize), String> {
    let all = window.available_monitors().map_err(|e| e.to_string())?;
    let here = window.current_monitor().ok().flatten();
    let at = all.iter().position(|m| here.as_ref().is_some_and(|c| c.position() == m.position())).unwrap_or(0);
    Ok((all.iter().map(|m| (m.size().width, m.size().height)).collect(), at))
}

#[tauri::command]
async fn capture_screen(window: tauri::WebviewWindow, index: usize) -> Result<tauri::ipc::Response, String> {
    let all = window.available_monitors().map_err(|e| e.to_string())?;
    let m = all.get(index).ok_or("that screen is gone")?;
    #[cfg(windows)]
    {
        let own = windows::Win32::Foundation::HWND(window.hwnd().map_err(|e| e.to_string())?.0);
        let (p, s) = (m.position(), m.size());
        screenshot::take(own, p.x, p.y, s.width as i32, s.height as i32).map(tauri::ipc::Response::new)
    }
    #[cfg(not(windows))]
    Err(format!("not available on this system ({:?})", m.name()))
}

/// Command-line switch: stay in the tray instead of opening the window.
const HIDDEN: &str = "--hidden";

#[tauri::command]
fn get_autostart() -> bool {
    #[cfg(windows)]
    return autostart::get();
    #[cfg(not(windows))]
    false
}

#[tauri::command]
fn set_autostart(on: bool) -> Result<(), String> {
    #[cfg(windows)]
    return autostart::set(on);
    #[cfg(not(windows))]
    Err(format!("not available on this system ({on})"))
}

/// Show a native toast. Clicking it brings the window forward and tells the UI which chat it was for.
#[tauri::command]
fn notify(title: String, body: String, chat: String, app: AppHandle) {
    #[cfg(windows)]
    {
        use tauri_winrt_notification::Toast;
        let id = app.config().identifier.clone();
        let handle = app.clone();
        let _ = Toast::new(&id)
            .title(&title)
            .text1(&body)
            .on_activated(move |_| {
                show_main(&handle);
                let _ = handle.emit("notif-click", chat.clone());
                Ok(())
            })
            .show();
    }
    #[cfg(not(windows))]
    let _ = (title, body, chat, app);
}

/// Remove this app's toasts from the Windows notification centre, so old message popups
/// are not left behind once you are looking at the app.
fn clear_toasts(app: &AppHandle) {
    close_toast(app);
    #[cfg(windows)]
    {
        use windows::core::HSTRING;
        use windows::UI::Notifications::ToastNotificationManager;
        let id = HSTRING::from(app.config().identifier.as_str());
        if let Ok(history) = ToastNotificationManager::History() {
            let _ = history.ClearWithId(&id);
        }
    }
    #[cfg(not(windows))]
    let _ = app;
}

fn show_main(app: &AppHandle) {
    clear_toasts(app);
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.show();
        let _ = w.unminimize();
        let _ = w.set_focus();
    }
}

// ---- custom notification popup: a small transparent window in a screen corner ----

/// Open a web link in the default browser. Only plain http(s) addresses are allowed, so a message can never
/// make the app launch a file or another kind of link; the address is passed as one argument, not through a shell.
#[tauri::command]
fn open_url(url: String) -> Result<(), String> {
    let lower = url.to_ascii_lowercase();
    let ok = (lower.starts_with("http://") || lower.starts_with("https://"))
        && url.len() <= 2048
        && url.len() > 10
        && !url.chars().any(|c| c.is_whitespace() || c.is_control() || c == '"');
    if !ok {
        return Err("that link is not allowed".into());
    }
    std::process::Command::new("rundll32")
        .args(["url.dll,FileProtocolHandler", &url])
        .spawn()
        .map(|_| ())
        .map_err(|e| e.to_string())
}

const TOAST_W: f64 = 380.0;

/// The part of the primary screen not covered by the taskbar, in physical pixels: (left, top, right, bottom).
#[cfg(windows)]
fn work_area() -> Option<(i32, i32, i32, i32)> {
    use windows::Win32::Foundation::RECT;
    use windows::Win32::UI::WindowsAndMessaging::{SystemParametersInfoW, SPI_GETWORKAREA, SYSTEM_PARAMETERS_INFO_UPDATE_FLAGS};
    let mut r = RECT::default();
    unsafe {
        SystemParametersInfoW(SPI_GETWORKAREA, 0, Some(&mut r as *mut RECT as *mut core::ffi::c_void), SYSTEM_PARAMETERS_INFO_UPDATE_FLAGS(0)).ok()?;
    }
    Some((r.left, r.top, r.right, r.bottom))
}

#[cfg(not(windows))]
fn work_area() -> Option<(i32, i32, i32, i32)> {
    None
}

/// Size the popup to `logical_h` and stick it to the chosen corner of the work area.
fn place_toast(app: &AppHandle, logical_h: f64) {
    let Some(w) = app.get_webview_window("toast") else { return };
    let sf = w.scale_factor().unwrap_or(1.0);
    let (wpx, hpx, margin) = ((TOAST_W * sf).round() as i32, (logical_h * sf).round() as i32, (4.0 * sf).round() as i32);
    let (l, t, r, b) = work_area().unwrap_or_else(|| match w.primary_monitor() {
        Ok(Some(m)) => (m.position().x, m.position().y, m.position().x + m.size().width as i32, m.position().y + m.size().height as i32),
        _ => (0, 0, 1920, 1040),
    });
    let corner = app.state::<Toast>().corner.lock().unwrap().clone();
    let x = if corner.ends_with('l') { l + margin } else { r - wpx - margin };
    let y = if corner.starts_with('t') { t + margin } else { b - hpx - margin };
    let _ = w.set_size(PhysicalSize::new(wpx.max(1) as u32, hpx.max(1) as u32));
    let _ = w.set_position(PhysicalPosition::new(x, y));
}

fn close_toast(app: &AppHandle) {
    let st = app.state::<Toast>();
    st.ready.store(false, Ordering::SeqCst);
    st.queue.lock().unwrap().clear();
    if let Some(w) = app.get_webview_window("toast") {
        let _ = w.destroy();
    }
}

/// Show a card in the popup, creating the popup window first if it is not open.
#[tauri::command]
async fn toast_show(app: AppHandle, payload: String, corner: String) -> Result<(), String> {
    let st = app.state::<Toast>();
    *st.corner.lock().unwrap() = corner;
    if app.get_webview_window("toast").is_some() {
        if st.ready.load(Ordering::SeqCst) {
            let _ = app.emit_to("toast", "toast-add", payload);
        } else {
            st.queue.lock().unwrap().push(payload);
        }
        return Ok(());
    }
    st.ready.store(false, Ordering::SeqCst);
    st.queue.lock().unwrap().push(payload);
    WebviewWindowBuilder::new(&app, "toast", WebviewUrl::App("toast.html".into()))
        .title("WaChat notification")
        .inner_size(TOAST_W, 120.0)
        .decorations(false)
        .transparent(true)
        .shadow(false)
        .always_on_top(true)
        .skip_taskbar(true)
        .resizable(false)
        .focused(false) // appearing must never steal the keyboard from what you are typing
        .build()
        .map_err(|e| e.to_string())?;
    place_toast(&app, 120.0);
    Ok(())
}

/// The popup page has loaded: hand over everything that arrived while it started.
#[tauri::command]
async fn toast_ready(app: AppHandle) {
    let st = app.state::<Toast>();
    st.ready.store(true, Ordering::SeqCst);
    let pending: Vec<String> = st.queue.lock().unwrap().drain(..).collect();
    for p in pending {
        let _ = app.emit_to("toast", "toast-add", p);
    }
}

#[tauri::command]
async fn toast_resize(app: AppHandle, height: f64) {
    place_toast(&app, height.clamp(40.0, 900.0));
}

#[tauri::command]
async fn toast_close(app: AppHandle) {
    close_toast(&app);
}

/// A button or click on a card: open the chat, send a quick reply, or mark it read.
#[tauri::command]
async fn toast_action(app: AppHandle, kind: String, chat: String, text: String) {
    match kind.as_str() {
        "open" => {
            show_main(&app);
            let _ = app.emit("notif-click", chat);
        }
        "reply" => {
            let _ = app.emit("toast-reply", serde_json::json!({ "chat": chat, "text": text }));
        }
        "read" => {
            let _ = app.emit("toast-read", chat);
        }
        _ => {}
    }
}
fn kill_core(app: &AppHandle) {
    if let Some(c) = app.state::<Core>().child.lock().unwrap().as_mut() {
        let _ = c.kill();
    }
}

fn main() {
    tauri::Builder::default()
        // Must be registered first: a second launch just focuses the running window.
        .plugin(tauri_plugin_single_instance::init(|app, _args, _cwd| show_main(app)))
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_notification::init())
        .manage(Core { stdin: Mutex::new(None), child: Mutex::new(None) })
        .manage(Toast { ready: AtomicBool::new(false), queue: Mutex::new(Vec::new()), corner: Mutex::new("br".into()) })
        .invoke_handler(tauri::generate_handler![core_send, set_unread, set_close_hides, notify, toast_show, toast_ready, toast_resize, toast_close, toast_action, open_url, get_autostart, set_autostart, screens, capture_screen])
        .setup(|app| {
            let mut cmd = Command::new(core_path());
            cmd.stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::inherit());
            #[cfg(windows)]
            cmd.creation_flags(0x08000000); // CREATE_NO_WINDOW
            let mut child = cmd.spawn().map_err(|e| format!("failed to start core: {e}"))?;
            let stdout = child.stdout.take().unwrap();
            let state = app.state::<Core>();
            *state.stdin.lock().unwrap() = child.stdin.take();
            *state.child.lock().unwrap() = Some(child);

            clear_toasts(app.handle()); // toasts left over from before this launch

            let handle = app.handle().clone();
            std::thread::spawn(move || {
                for line in BufReader::new(stdout).lines().map_while(Result::ok) {
                    let _ = handle.emit("core-event", line);
                }
                let _ = handle.emit("core-event", r#"{"type":"core_exited"}"#);
            });

            // Tray: left click shows the window, menu has Show / Quit.
            let show = MenuItem::with_id(app, "show", "Show WaChat", true, None::<&str>)?;
            let quit = MenuItem::with_id(app, "quit", "Quit", true, None::<&str>)?;
            let menu = Menu::with_items(app, &[&show, &quit])?;
            TrayIconBuilder::with_id("main")
                .icon(app.default_window_icon().unwrap().clone())
                .tooltip("WaChat")
                .menu(&menu)
                .show_menu_on_left_click(false)
                .on_menu_event(|app, event| match event.id.as_ref() {
                    "show" => show_main(app),
                    "quit" => {
                        kill_core(app);
                        app.exit(0);
                    }
                    _ => {}
                })
                .on_tray_icon_event(|tray, event| {
                    if let TrayIconEvent::Click {
                        button: MouseButton::Left,
                        button_state: MouseButtonState::Up,
                        ..
                    } = event
                    {
                        show_main(tray.app_handle());
                    }
                })
                .build(app)?;

            if !std::env::args().any(|a| a == HIDDEN) {
                show_main(app.handle());
            }
            Ok(())
        })
        // Closing hides the window to the tray (so messages keep arriving) unless the user chose to quit.
        .on_window_event(|window, event| {
            if window.label() != "main" {
                return;
            }
            if let WindowEvent::Focused(true) = event {
                clear_toasts(window.app_handle());
            }
            if let WindowEvent::CloseRequested { api, .. } = event {
                if CLOSE_HIDES.load(Ordering::Relaxed) {
                    api.prevent_close();
                    let _ = window.hide();
                } else {
                    kill_core(window.app_handle());
                }
            }
        })
        .build(tauri::generate_context!())
        .expect("error while building app")
        .run(|app, event| {
            if let RunEvent::Exit = event {
                kill_core(app);
            }
        });
}

#[cfg(all(test, windows))]
mod screenshot_test {
    /// Needs a desktop, so it only runs when asked for: cargo test -- --ignored
    #[test]
    #[ignore]
    fn reads_a_piece_of_the_screen() {
        let bmp = super::screenshot::take(windows::Win32::Foundation::HWND::default(), 0, 0, 33, 20).unwrap();
        assert_eq!((&bmp[..2], bmp.len()), (&b"BM"[..], 54 + 100 * 20)); // rows are padded to 4 bytes
    }
}
