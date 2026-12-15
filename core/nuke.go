package main

import (
	_ "embed"
)

// The sticker the nuke button sends. It lives inside the program, so it works on every computer.
//
//go:embed assets/nuke.webp
var nukeSticker []byte
