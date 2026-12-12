// Package service holds the core use cases.
package service

import (
	"context"
	"time"

	"mauticgo/internal/platform/module"
)

// Pinger checks a dependency. *db.DB implements it.
type Pinger interface {
	Ping(ctx context.Context) error
}

// CheckTimeout limits each health check.
const CheckTimeout = 2 * time.Second

// Service gives the health and version data.
type Service struct {
	db    Pinger
	build module.BuildInfo
}

// New returns a Service.
func New(db Pinger, build module.BuildInfo) *Service { return &Service{db: db, build: build} }

// CheckResult is the result of one check.
type CheckResult struct {
	Name string
	Err  error
}

// Health runs all checks. Now the only check is the database (the primary
// and, when configured, the replica).
func (s *Service) Health(ctx context.Context) []CheckResult {
	ctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()
	return []CheckResult{{Name: "db", Err: s.db.Ping(ctx)}}
}

// Build gives the build info of the binary.
func (s *Service) Build() module.BuildInfo { return s.build }
