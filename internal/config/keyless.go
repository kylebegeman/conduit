package config

// OpenToOtherDevices reports whether the gateway can be reached from outside this computer and
// serves a request that brings no key. Embedded accounts never get this far: Validate refuses it.
func (fc *FileConfig) OpenToOtherDevices() bool {
	local := fc.Listeners.Local
	if local.RequireAuth || localOnly(local.Addr) {
		return false
	}
	if len(fc.Clients) == 0 {
		return true
	}
	// A request without a key counts for the default client, when that is the only one.
	cl, ok := fc.Clients[local.DefaultClient]
	return ok && len(fc.Clients) == 1 && len(cl.DeviceKeys) == 0
}
