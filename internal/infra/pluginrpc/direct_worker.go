package pluginrpc

// Desktop workers now use sdk.ServeDesktop. These host-side method names
// remain available for installed packages predating SDK descriptors.
func (p *Process) desktopMethod(id string) string {
	if p.provider != nil {
		return "desktop"
	}
	return id
}
