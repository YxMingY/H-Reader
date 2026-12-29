//go:build !windows

package update

func installed() bool                                 { return false }
func launchHelper(string, ticket, func() error) error { return notInstalled }
func RunHelper() (bool, error)                        { return false, nil }
