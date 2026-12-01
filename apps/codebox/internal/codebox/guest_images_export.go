package codebox

// DefaultGuestImage returns the pinned OCI image reference used for standard
// Microsandbox guests (OpenCode and Pi).
func DefaultGuestImage() string {
	return msbImage
}

// BrowserGuestImage returns the pinned OCI image reference used for browser-MCP
// Microsandbox guests.
func BrowserGuestImage() string {
	return msbBrowserImage
}
