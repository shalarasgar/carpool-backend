package server

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"testing"
	"time"

	"github.com/shalarasgar/carpool-backend/internal/testdb"
)

// News broadcasts end to end: an admin writes, tests and launches a broadcast, the
// scheduler fans it out, and the app's inbox shows it. Runs when CARPOOL_TEST_DATABASE_URL
// is set.
func TestBroadcastsEndToEnd(t *testing.T) {
	userPhone := e2ePhone("6")
	e := startE2E(t, "", userPhone)
	// Alone among the broadcast tests, with what earlier runs left due already sent.
	testdb.LockBroadcasts(t, e.pool)
	for range 5 {
		if err := e.broadcasts.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	user := e.login(userPhone, "device-b")
	tag := fmt.Sprintf("e2e%06d", rand.IntN(1000000))

	// Broadcasts are admin-only.
	e.call("POST", "/admin/v1/staff", e2eAdminToken, map[string]any{
		"login": tag + "-mod", "name": "Mod " + tag, "role": "moderator", "password": "moder password 1",
	}, http.StatusCreated)
	modToken := e.call("POST", "/admin/v1/auth/login", "", map[string]any{"login": tag + "-mod", "password": "moder password 1"}, http.StatusOK)["token"].(string)
	e.call("GET", "/admin/v1/broadcasts", modToken, nil, http.StatusForbidden)
	e.call("POST", "/admin/v1/broadcasts", modToken, map[string]any{}, http.StatusForbidden)

	// Validation names the field.
	bad := e.call("POST", "/admin/v1/broadcasts", e2eAdminToken, map[string]any{
		"body_tk": "Tekst", "segment": "all",
	}, http.StatusUnprocessableEntity)
	if bad["error"].(map[string]any)["field"] != "title_tk" {
		t.Fatalf("missing title = %v", bad)
	}
	e.call("POST", "/admin/v1/broadcasts", e2eAdminToken, map[string]any{
		"title_tk": "T", "body_tk": "B", "segment": "all", "repeat_days": []int{1}, "time_of_day": "8:00",
	}, http.StatusUnprocessableEntity)

	places := e.call("GET", "/admin/v1/locations", e2eAdminToken, nil, http.StatusOK)["items"].([]any)
	if len(places) == 0 {
		t.Fatal("no locations for targeting")
	}
	size := e.call("POST", "/admin/v1/broadcasts/audience", e2eAdminToken, map[string]any{"segment": "never_travelled"}, http.StatusOK)
	if size["recipients"].(float64) < 1 {
		t.Fatalf("audience = %v", size)
	}

	// A weekly draft keeps its schedule in the response.
	weekly := e.call("POST", "/admin/v1/broadcasts", e2eAdminToken, map[string]any{
		"title_tk": "Hepdelik", "body_tk": "Duşenbe", "segment": "drivers",
		"repeat_days": []int{1, 5}, "time_of_day": "08:30", "send_late": false,
	}, http.StatusCreated)
	if weekly["status"] != "draft" || weekly["time_of_day"] != "08:30" || weekly["send_late"] != false ||
		len(weekly["repeat_days"].([]any)) != 2 || weekly["created_by_name"] != "ADMIN_TOKEN" {
		t.Fatalf("weekly draft = %v", weekly)
	}
	weekly = e.call("POST", "/admin/v1/broadcasts/"+weekly["id"].(string)+"/launch", e2eAdminToken, nil, http.StatusOK)
	if weekly["status"] != "scheduled" || weekly["next_run_at"] == nil {
		t.Fatalf("launched weekly = %v", weekly)
	}
	e.call("POST", "/admin/v1/broadcasts/"+weekly["id"].(string)+"/pause", e2eAdminToken, nil, http.StatusOK)
	e.call("POST", "/admin/v1/broadcasts/"+weekly["id"].(string)+"/cancel", e2eAdminToken, nil, http.StatusOK)
	e.call("POST", "/admin/v1/broadcasts/"+weekly["id"].(string)+"/resume", e2eAdminToken, nil, http.StatusConflict)

	// A one-off to everyone who never travelled: the new user is one.
	news := e.call("POST", "/admin/v1/broadcasts", e2eAdminToken, map[string]any{
		"title_tk": "Salam " + tag, "body_tk": "Ilkinji syýahatyňyzy tapyň",
		"title_ru": "Привет " + tag, "body_ru": "Найдите первую поездку",
		"segment": "never_travelled", "target": "search",
	}, http.StatusCreated)
	id := news["id"].(string)

	// A test send goes to the given number only and shows in the run history.
	e.call("POST", "/admin/v1/broadcasts/"+id+"/test", e2eAdminToken, map[string]any{"phone": "+99365000000"}, http.StatusNotFound)
	e.call("POST", "/admin/v1/broadcasts/"+id+"/test", e2eAdminToken, map[string]any{"phone": userPhone}, http.StatusCreated)
	// Only this test's news: store tests on the shared database may send this user theirs.
	ours := func() []map[string]any {
		var out []map[string]any
		for _, it := range e.call("GET", "/v1/me/notifications", user, nil, http.StatusOK)["items"].([]any) {
			if n := it.(map[string]any); n["title"] == "Привет "+tag {
				out = append(out, n)
			}
		}
		return out
	}
	inbox := ours()
	if len(inbox) != 1 {
		t.Fatalf("inbox after the test send = %v", inbox)
	}

	e.call("POST", "/admin/v1/broadcasts/"+id+"/launch", e2eAdminToken, nil, http.StatusOK)
	if err := e.broadcasts.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := e.call("GET", "/admin/v1/broadcasts/"+id, e2eAdminToken, nil, http.StatusOK)
	last, _ := got["last_run"].(map[string]any)
	if got["status"] != "finished" || last == nil || last["status"] != "sent" || last["recipients"].(float64) < 1 {
		t.Fatalf("after the run = %v", got)
	}
	runs := e.call("GET", "/admin/v1/broadcasts/"+id+"/runs", e2eAdminToken, nil, http.StatusOK)["items"].([]any)
	if len(runs) != 2 || runs[1].(map[string]any)["status"] != "test" {
		t.Fatalf("runs = %v", runs)
	}

	// The inbox has the real news (in the user's language) above the test one.
	inbox = ours()
	if len(inbox) != 2 {
		t.Fatalf("inbox = %v", inbox)
	}
	first := inbox[0]
	if first["type"] != "news" || first["target"] != "search" || first["body"] != "Найдите первую поездку" {
		t.Fatalf("news row = %v", first)
	}

	// The user turns news off.
	me := e.call("PATCH", "/v1/me", user, map[string]any{"news_push": false}, http.StatusOK)
	if me["news_push"] != false {
		t.Fatalf("me = %v", me)
	}

	// The finished broadcast cannot change or be deleted; the actions are in the audit log.
	e.call("PUT", "/admin/v1/broadcasts/"+id, e2eAdminToken, map[string]any{
		"title_tk": "T", "body_tk": "B", "segment": "all",
	}, http.StatusConflict)
	e.call("DELETE", "/admin/v1/broadcasts/"+id, e2eAdminToken, nil, http.StatusConflict)
	log := e.call("GET", "/admin/v1/audit?action=broadcast.test", e2eAdminToken, nil, http.StatusOK)["items"].([]any)
	if len(log) == 0 || log[0].(map[string]any)["target"] != id {
		t.Fatalf("audit = %v", log)
	}

	// Scheduled one-offs in the past are refused at launch.
	past := e.call("POST", "/admin/v1/broadcasts", e2eAdminToken, map[string]any{
		"title_tk": "Gijä", "body_tk": "Gijä", "segment": "all", "send_at": time.Now().Add(-time.Hour),
	}, http.StatusCreated)
	e.call("POST", "/admin/v1/broadcasts/"+past["id"].(string)+"/launch", e2eAdminToken, nil, http.StatusUnprocessableEntity)
	e.call("DELETE", "/admin/v1/broadcasts/"+past["id"].(string), e2eAdminToken, nil, http.StatusNoContent)
}
