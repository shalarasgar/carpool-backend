package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

// The app update policy end to end: the admin sets it, the public check reports it,
// and the API refuses builds below the minimum. Runs when CARPOOL_TEST_DATABASE_URL is set.
func TestAppVersionPolicyEndToEnd(t *testing.T) {
	userPhone := e2ePhone("6")
	e := startE2E(t, "", userPhone)
	user := e.login(userPhone, "device-v")

	list := e.call("GET", "/admin/v1/app-versions", e2eAdminToken, nil, http.StatusOK)["items"].([]any)
	var original map[string]any
	for _, it := range list {
		if p := it.(map[string]any); p["platform"] == "android" {
			original = p
		}
	}
	if original == nil {
		t.Fatalf("no android policy: %v", list)
	}
	t.Cleanup(func() {
		e.call("PUT", "/admin/v1/app-versions/android", e2eAdminToken, map[string]any{
			"latest_build": original["latest_build"], "min_build": original["min_build"], "store_url": original["store_url"],
		}, http.StatusOK)
	})

	// The minimum may not exceed the latest build; unknown platforms do not exist.
	e.call("PUT", "/admin/v1/app-versions/android", e2eAdminToken, map[string]any{"latest_build": 2, "min_build": 3}, http.StatusUnprocessableEntity)
	e.call("PUT", "/admin/v1/app-versions/web", e2eAdminToken, map[string]any{}, http.StatusNotFound)
	saved := e.call("PUT", "/admin/v1/app-versions/android", e2eAdminToken, map[string]any{
		"latest_build": 6, "min_build": 3, "store_url": "https://play.google.com/store/apps/details?id=com.yolugra.yolugra",
		"message_ru": "Обновите приложение",
	}, http.StatusOK)
	if saved["min_build"] != float64(3) || saved["updated_by"] != "ADMIN_TOKEN" {
		t.Fatalf("saved = %v", saved)
	}

	for build, want := range map[string]string{"2": "required", "4": "optional", "6": "none", "": "none"} {
		got := e.call("GET", "/v1/app/version?platform=android&build="+build, "", nil, http.StatusOK)
		if got["update"] != want {
			t.Errorf("build %q: %v", build, got)
		}
	}
	if got := e.call("GET", "/v1/app/version?platform=android&build=4", "", nil, http.StatusOK); got["message"] != "Обновите приложение" {
		t.Fatalf("message in the request language = %v", got)
	}
	e.call("GET", "/v1/app/version?platform=web&build=4", "", nil, http.StatusUnprocessableEntity)

	request := func(path, build string) (int, map[string]any) {
		req, _ := http.NewRequest("GET", e.srv.URL+path, &bytes.Buffer{})
		req.Header.Set("Authorization", "Bearer "+user)
		if build != "" {
			req.Header.Set("X-App-Platform", "android")
			req.Header.Set("X-App-Build", build)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	status, body := request("/v1/me", "2")
	if status != http.StatusUpgradeRequired || errCode(body) != "UPDATE_REQUIRED" ||
		body["error"].(map[string]any)["details"].(map[string]any)["min_build"] != "3" {
		t.Fatalf("old build: %d %v", status, body)
	}
	// A blocked build still learns why, and newer or unlabelled clients pass.
	if status, _ := request("/v1/app/version?platform=android&build=2", "2"); status != http.StatusOK {
		t.Fatalf("version check from a blocked build: %d", status)
	}
	for _, build := range []string{"4", ""} {
		if status, _ := request("/v1/me", build); status != http.StatusOK {
			t.Fatalf("build %q: %d", build, status)
		}
	}

	log := e.call("GET", "/admin/v1/audit?action=app_version.update", e2eAdminToken, nil, http.StatusOK)["items"].([]any)
	if len(log) == 0 || log[0].(map[string]any)["target"] != "android" {
		t.Fatalf("audit = %v", log)
	}
}
