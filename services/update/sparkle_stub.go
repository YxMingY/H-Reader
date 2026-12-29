//go:build !darwin || !cgo || !sparkle || !arm64

package update

func macCapability() (bool, string) { return false, "" }
func startMac(Result) error         { return notInstalled }
func macState() string              { return "idle" }
func resumeMac() error              { return notInstalled }
