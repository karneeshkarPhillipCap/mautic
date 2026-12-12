// Package domain holds the core types. It has no I/O.
package domain

// Health is the JSON body of GET /_go/health.
type Health struct {
	// Status is "ok" when all checks pass, else "error".
	Status string `json:"status"`
	// Checks gives "ok" or "error" for each check. The error text is only
	// in the log, because the endpoint has no authentication.
	Checks map[string]string `json:"checks"`
}
