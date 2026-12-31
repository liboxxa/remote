// Package configenv keeps existing host and signaling deployments usable
// while their environment variables are being renamed.
package configenv

import (
	"os"
	"strings"
)

// Name selects a value and its optional file as a pair. An explicitly empty
// current setting disables fallback, including to a legacy secret file.
func Name(key string) string {
	_, direct := os.LookupEnv(key)
	_, file := os.LookupEnv(key + "_FILE")
	legacy := strings.Replace(key, "REMOTE_", "ROMATE_", 1)
	if !direct && !file {
		if _, ok := os.LookupEnv(legacy); ok {
			return legacy
		}
		if _, ok := os.LookupEnv(legacy + "_FILE"); ok {
			return legacy
		}
	}
	return key
}

func Get(key string) string { return os.Getenv(Name(key)) }
