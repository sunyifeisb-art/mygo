//go:build !(windows && (amd64 || arm64))

package mygo

import "errors"

var errNoAutomation = errors.New("mygo: window automation is available on Windows only")

// Automate drives the window's content (see AutomationInput); it is
// available on Windows only.
func (w *Window) Automate(AutomationInput) (AutomationResult, error) {
	return AutomationResult{}, errNoAutomation
}

// AutomationCapture returns the window's content as PNG, drawing a frame
// first when it is out of sight; it is available on Windows only.
func (w *Window) AutomationCapture() ([]byte, error) { return nil, errNoAutomation }

// AutomationSize returns the size of the window's content in DIPs.
func (w *Window) AutomationSize() (width, height int) { return 0, 0 }
