#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::io::{BufRead, BufReader, Write};
use std::path::PathBuf;
use std::process::{Child, ChildStdin, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Mutex;
use tauri::menu::{Menu, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Emitter, Manager, RunEvent, State, WindowEvent};

#[cfg(windows)]
use std::os::windows::process::CommandExt;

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
        .invoke_handler(tauri::generate_handler![core_send, set_unread, set_close_hides, notify])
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
            Ok(())
        })
        // Closing hides the window to the tray (so messages keep arriving) unless the user chose to quit.
        .on_window_event(|window, event| {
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
