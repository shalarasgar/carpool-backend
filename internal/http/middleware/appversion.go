package middleware

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/shalarasgar/carpool-backend/internal/appversion"
	httperr "github.com/shalarasgar/carpool-backend/internal/http/errors"
)

// Headers the app sends with every request, so the API can refuse builds that must update.
const (
	HeaderAppPlatform = "X-App-Platform"
	HeaderAppBuild    = "X-App-Build"
)

// AppVersionChecker decides whether a build must update. service.AppVersions implements it.
type AppVersionChecker interface {
	Blocked(ctx context.Context, platform string, build int) (appversion.Policy, bool)
}

// AppVersionGate answers 426 UPDATE_REQUIRED to /v1 requests from an app build below
// the platform's minimum. Requests without the headers (old builds, scripts) and the
// version check itself pass, so the app can always learn that it must update. Nil
// checker passes everything.
func AppVersionGate(checker AppVersionChecker) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if checker == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			platform := r.Header.Get(HeaderAppPlatform)
			if platform == "" || !strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.Path == "/v1/app/version" {
				next.ServeHTTP(w, r)
				return
			}
			build, err := strconv.Atoi(r.Header.Get(HeaderAppBuild))
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			policy, blocked := checker.Blocked(r.Context(), platform, build)
			if !blocked {
				next.ServeHTTP(w, r)
				return
			}
			httperr.WriteJSON(w, http.StatusUpgradeRequired, httperr.Envelope{Error: httperr.Body{
				Code: "UPDATE_REQUIRED", Message: "This app version is no longer supported; please update",
				Details: map[string]string{"store_url": policy.StoreURL, "min_build": strconv.Itoa(policy.MinBuild)},
			}})
		})
	}
}
