//go:build !windows

package service

// connectSCM has no SCM to reach off Windows; WindowsPlatform runs here only
// against a fake one.
func connectSCM() (scmConn, error) { return nil, ErrUnsupportedSystem }

// queryService has no SCM to read off Windows.
func queryService(string) (ServiceQuery, error) { return ServiceQuery{}, ErrUnsupportedSystem }
