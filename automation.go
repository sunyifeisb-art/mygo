package mygo

// Automation drives a window showing Content as a person would, for tools
// that operate an app on its user's behalf (an MCP server, a test script):
// it reads the controls assistive technology sees, and sends pointer, key and
// text input through the same handler as the system's. It works on windows
// out of sight too, hidden or minimized, drawing the frames input needs
// itself. It is the app's to offer: nothing reaches a window but through
// the app calling Window.Automate.

// AutomationPoint is a point in a window's content, in DIPs.
type AutomationPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// AutomationInput is what Window.Automate does: "inspect" reads the
// controls; "click", "double_click", "right_click", "move", "drag",
// "scroll", "key" and "type" send input; "tap", "long_press" and
// "swipe" (along Path) are a finger on a touchscreen, through the
// window's touch gesture (Windows' WM_POINTER); an action a control lists
// ("activate", "focus", "increment", "decrement", "set_value",
// "scroll_into_view", "expand", "collapse") performs it on Element.
type AutomationInput struct {
	Action  string            `json:"action"`
	Element string            `json:"element,omitempty"`
	Point   *AutomationPoint  `json:"point,omitempty"`
	Path    []AutomationPoint `json:"path,omitempty"`
	DX      float64           `json:"dx,omitempty"`
	DY      float64           `json:"dy,omitempty"`
	Key     string            `json:"key,omitempty"`
	Mods    []string          `json:"mods,omitempty"`
	Text    string            `json:"text,omitempty"`
}

// AutomationNode is a control of the window, as assistive technology sees
// it. Bounds are X, Y, width and height in content DIPs.
type AutomationNode struct {
	ID          string     `json:"id"`
	Parent      int        `json:"parent"`
	Role        string     `json:"role"`
	Label       string     `json:"label,omitempty"`
	Value       string     `json:"value,omitempty"`
	Description string     `json:"description,omitempty"`
	Bounds      [4]float64 `json:"bounds"`
	Disabled    bool       `json:"disabled,omitempty"`
	Offscreen   bool       `json:"offscreen,omitempty"`
	Selected    bool       `json:"selected,omitempty"`
	Checked     bool       `json:"checked,omitempty"`
	Actions     []string   `json:"actions,omitempty"`
}

// AutomationResult is what Window.Automate found or did.
type AutomationResult struct {
	Title  string           `json:"title"`
	Width  int              `json:"width"`
	Height int              `json:"height"`
	Focus  string           `json:"focus,omitempty"`
	Nodes  []AutomationNode `json:"nodes,omitempty"`
	// Pointer is where the input left the pointer, in content DIPs, for
	// input that moved it.
	Pointer *AutomationPoint `json:"pointer,omitempty"`
	// Background is set when the window was hidden or minimized: the
	// input reached it all the same, and frames were drawn for it.
	Background bool `json:"background,omitempty"`
}
