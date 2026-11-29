// Package appversion holds the update policy of the mobile app: which builds must
// update and which are offered an update. Staff set it per platform in the admin panel.
// It has no database or HTTP code.
package appversion

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Platform is a mobile platform the app ships on.
type Platform string

const (
	Android Platform = "android"
	IOS     Platform = "ios"
)

// Valid reports whether p is a known platform.
func (p Platform) Valid() bool { return p == Android || p == IOS }

// Update is what a build should do.
type Update string

const (
	// UpdateNone: the build is current, or the policy is not set.
	UpdateNone Update = "none"
	// UpdateOptional: a newer build exists; the app offers it and the user may postpone.
	UpdateOptional Update = "optional"
	// UpdateRequired: the build is below the minimum; the app blocks until it is updated,
	// and the API answers its requests with 426.
	UpdateRequired Update = "required"
)

// Limits.
const (
	MaxBuild   = 1_000_000_000
	MaxMessage = 300
	MaxURL     = 500
)

var ErrNotFound = errors.New("platform not found")

// FieldError is a rejected input field. errors.Is(err, ErrValidation) is true.
type FieldError struct {
	Field  string
	Reason string
}

// ErrValidation matches every FieldError.
var ErrValidation = errors.New("validation")

func (e *FieldError) Error() string        { return e.Field + ": " + e.Reason }
func (e *FieldError) Is(target error) bool { return target == ErrValidation }

func invalid(field, reason string) error { return &FieldError{Field: field, Reason: reason} }

// Policy is the update policy of one platform. Builds are the store build numbers
// (versionCode on Android, the part after "+" in pubspec.yaml). Zero disables a bound.
type Policy struct {
	Platform Platform
	// LatestBuild is the newest build in the store; lower builds are offered an update.
	LatestBuild int
	// MinBuild is the oldest build that may still use the API; lower builds must update.
	MinBuild int
	// StoreURL opens the store page when the in-app update flow is not available.
	StoreURL string
	// Message overrides the app's own update text, per language; empty keeps it.
	MessageTK, MessageRU, MessageEN string
	UpdatedAt                       time.Time
	UpdatedBy                       string
}

// For is what build should do under p. An unknown build (zero or negative, an app too
// old to report one) is never blocked here.
func (p Policy) For(build int) Update {
	switch {
	case build <= 0:
		return UpdateNone
	case build < p.MinBuild:
		return UpdateRequired
	case build < p.LatestBuild:
		return UpdateOptional
	}
	return UpdateNone
}

// Message is the update text for locale, falling back to Turkmen. Empty means the app
// shows its built-in text.
func (p Policy) Message(locale string) string {
	switch {
	case locale == "ru" && p.MessageRU != "":
		return p.MessageRU
	case locale == "en" && p.MessageEN != "":
		return p.MessageEN
	}
	return p.MessageTK
}

// Normalize trims and validates p.
func (p *Policy) Normalize() error {
	if !p.Platform.Valid() {
		return invalid("platform", "unknown")
	}
	if p.LatestBuild < 0 || p.LatestBuild > MaxBuild {
		return invalid("latest_build", "range")
	}
	if p.MinBuild < 0 || p.MinBuild > MaxBuild {
		return invalid("min_build", "range")
	}
	// Requiring a build the store does not offer would lock everyone out.
	if p.MinBuild > p.LatestBuild {
		return invalid("min_build", "above_latest")
	}
	p.StoreURL = strings.TrimSpace(p.StoreURL)
	if p.StoreURL != "" && (!strings.HasPrefix(p.StoreURL, "https://") || len(p.StoreURL) > MaxURL ||
		strings.ContainsAny(p.StoreURL, " \t\r\n")) {
		return invalid("store_url", "format")
	}
	for _, f := range []struct {
		name string
		v    *string
	}{{"message_tk", &p.MessageTK}, {"message_ru", &p.MessageRU}, {"message_en", &p.MessageEN}} {
		*f.v = strings.TrimSpace(*f.v)
		if utf8.RuneCountInString(*f.v) > MaxMessage {
			return invalid(f.name, "length")
		}
	}
	return nil
}
