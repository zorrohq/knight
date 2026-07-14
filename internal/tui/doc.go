// Package tui implements the Bubble Tea front-end of Knight v2's watch mode.
// `knight watch` starts the watch.Engine and hands it to tui.Run, which
// drives a full-screen dashboard (Jobs / Activity tabs) until the user
// quits; the caller then stops the Engine.
package tui
