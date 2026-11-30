package testutil

// ThirdPartyTrackerRowJSON is a one-row backend-rows document declaring a
// tracker-axis Connector name that no first-party backend is registered
// under, reading its credential from credEnv.
func ThirdPartyTrackerRowJSON(name, credEnv string) string {
	return `[{"name":"` + name + `","module":"/nonexistent.wasm","credentialEnv":"` + credEnv + `","axes":["tracker"],
"routes":[{"method":"GET","host":"` + name + `.example","path":"/x"}]}]`
}
