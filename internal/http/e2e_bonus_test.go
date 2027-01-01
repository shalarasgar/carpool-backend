package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// The points programme from enrollment to payout, through the real router and PostgreSQL.
func TestBonusEndToEnd(t *testing.T) {
	driverPhone, passengerPhone := e2ePhone("6"), e2ePhone("7")
	e := startE2E(t, "", driverPhone, passengerPhone)
	driver := e.login(driverPhone, "bonus-driver-"+driverPhone[1:])
	e.call("PATCH", "/v1/me", driver, map[string]string{"first_name": "Merdan", "last_name": "Ataýew"}, http.StatusOK)
	passenger := e.login(passengerPhone, "bonus-passenger-"+passengerPhone[1:])
	e.call("PATCH", "/v1/me", passenger, map[string]string{"first_name": "Aýna", "last_name": "Orazowa"}, http.StatusOK)

	if mine := e.call("GET", "/v1/me/bonus", driver, nil, http.StatusOK); mine["enrolled"] != false {
		t.Fatalf("before enrollment = %v", mine)
	}
	e.call("GET", "/v1/me/bonus/history", driver, nil, http.StatusNotFound)
	e.call("GET", "/admin/v1/bonus/drivers", driver, nil, http.StatusUnauthorized)
	enrolled := e.call("POST", "/admin/v1/bonus/drivers", e2eAdminToken,
		map[string]string{"phone": driverPhone, "note": "Mary"}, http.StatusCreated)
	id := enrolled["id"].(string)
	if enrolled["first_name"] != "Merdan" || enrolled["active"] != true || enrolled["phone"] != driverPhone {
		t.Fatalf("enrolled = %v", enrolled)
	}
	again := e.call("POST", "/admin/v1/bonus/drivers", e2eAdminToken, map[string]string{"phone": driverPhone}, http.StatusConflict)
	if errCode(again) != "ALREADY_ENROLLED" {
		t.Fatalf("again = %v", again)
	}
	e.call("POST", "/admin/v1/bonus/drivers", e2eAdminToken, map[string]string{"phone": "123"}, http.StatusUnprocessableEntity)

	tripID := e.approvedTrip(driver, passenger)
	state := e.call("GET", "/v1/trips/"+tripID+"/checkin", passenger, nil, http.StatusOK)
	if state["required"] != true || state["start_done"] != false {
		t.Fatalf("state = %v", state)
	}
	early := e.call("POST", "/v1/trips/"+tripID+"/checkin", passenger, checkinBody("start", 37.95, 58.38), http.StatusConflict)
	if errCode(early) != "CHECKIN_CLOSED" {
		t.Fatalf("two days early = %v", early)
	}
	e.departed(tripID)
	e.call("POST", "/v1/trips/"+tripID+"/checkin", passenger, map[string]any{"stage": "start"}, http.StatusUnprocessableEntity)
	for _, token := range []string{driver, passenger} {
		e.call("POST", "/v1/trips/"+tripID+"/checkin", token, checkinBody("start", 37.95, 58.38), http.StatusNoContent)
	}
	due := e.call("GET", "/v1/me/checkins", passenger, nil, http.StatusOK)
	if len(due["due"].([]any)) != 0 || len(due["upcoming"].([]any)) != 0 {
		t.Fatalf("on the way = %v", due)
	}
	e.call("POST", "/v1/trips/"+tripID+"/complete", driver, nil, http.StatusOK)
	due = e.call("GET", "/v1/me/checkins", passenger, nil, http.StatusOK)
	if list := due["due"].([]any); len(list) != 1 || list[0].(map[string]any)["stage"] != "end" || list[0].(map[string]any)["trip_id"] != tripID {
		t.Fatalf("after the trip = %v", due)
	}

	mine := e.call("GET", "/v1/me/bonus", driver, nil, http.StatusOK)
	if mine["enrolled"] != true || mine["balance"].(float64) != 0 || mine["pending"].(float64) != 10 {
		t.Fatalf("mine = %v", mine)
	}
	history := e.call("GET", "/v1/me/bonus/history", driver, nil, http.StatusOK)["items"].([]any)
	line := history[0].(map[string]any)["trip"].(map[string]any)
	if len(history) != 1 || line["passengers"].(float64) != 1 || line["points"].(float64) != 0 || line["pending"].(float64) != 10 {
		t.Fatalf("history = %v", history)
	}
	detail := e.call("GET", "/v1/me/bonus/trips/"+tripID, driver, nil, http.StatusOK)
	raw, _ := json.Marshal(detail)
	if len(detail["passengers"].([]any)) != 1 || bytes.Contains(raw, []byte("flags")) || bytes.Contains(raw, []byte(passengerPhone)) {
		t.Fatalf("the driver sees too much or too little: %s", raw)
	}
	e.checkAdminBonus(t, id, driverPhone)
}

// checkAdminBonus walks the panel's side: flags, the payout step, taking points back.
func (e e2e) checkAdminBonus(t *testing.T, id, driverPhone string) {
	t.Helper()
	base := "/admin/v1/bonus/drivers/" + id
	list := e.call("GET", "/admin/v1/bonus/drivers?q="+driverPhone[4:], e2eAdminToken, nil, http.StatusOK)["items"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["pending"].(float64) != 10 {
		t.Fatalf("list = %v", list)
	}
	// Nobody confirmed the arrival.
	trips := e.call("GET", base+"/trips?filter=suspicious", e2eAdminToken, nil, http.StatusOK)["items"].([]any)
	if len(trips) != 1 {
		t.Fatalf("suspicious trips = %v", trips)
	}
	award := trips[0].(map[string]any)["awards"].([]any)[0].(map[string]any)
	waiting := e.call("GET", base+"/trips?filter=pending", e2eAdminToken, nil, http.StatusOK)["items"].([]any)
	if len(waiting) != 1 || award["status"] != "pending" {
		t.Fatalf("waiting = %v, award = %v", waiting, award)
	}
	if award["ordinal"].(float64) != 1 || award["flags"].([]any)[0] != "location_missing" {
		t.Fatalf("award = %v", award)
	}
	if p := e.call("GET", base+"/passengers", e2eAdminToken, nil, http.StatusOK)["items"].([]any); len(p) != 1 {
		t.Fatalf("passengers = %v", p)
	}
	confirmed := e.call("POST", "/admin/v1/bonus/awards/"+award["id"].(string)+"/confirm", e2eAdminToken, nil, http.StatusOK)
	if confirmed["balance"].(float64) != 10 || confirmed["pending"].(float64) != 0 {
		t.Fatalf("confirmed = %v", confirmed)
	}
	request := "aaaaaaaa-0000-4000-8000-" + driverPhone[1:12] + "0"
	poor := e.call("POST", base+"/payouts", e2eAdminToken, map[string]any{"points": 40, "request_id": request}, http.StatusConflict)
	if errCode(poor) != "INSUFFICIENT_POINTS" {
		t.Fatalf("payout = %v", poor)
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE bonus_awards SET points = 90 WHERE id = $1::uuid`, award["id"]); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"points": 80, "request_id": request}
	if paid := e.call("POST", base+"/payouts", e2eAdminToken, body, http.StatusCreated); paid["amount"].(float64) != 80 {
		t.Fatalf("payout = %v", paid)
	}
	e.call("POST", base+"/payouts", e2eAdminToken, body, http.StatusOK)
	e.call("POST", "/admin/v1/bonus/awards/"+award["id"].(string)+"/void", e2eAdminToken, map[string]string{"reason": ""}, http.StatusUnprocessableEntity)
	voided := e.call("POST", "/admin/v1/bonus/awards/"+award["id"].(string)+"/void", e2eAdminToken, map[string]string{"reason": "x"}, http.StatusConflict)
	if errCode(voided) != "POINTS_PAID" {
		t.Fatalf("void = %v", voided)
	}
	if ops := e.call("GET", base+"/operations", e2eAdminToken, nil, http.StatusOK)["items"].([]any); len(ops) != 1 {
		t.Fatalf("operations = %v", ops)
	}
	off := e.call("PATCH", base, e2eAdminToken, map[string]any{"active": false}, http.StatusOK)
	if off["active"] != false || off["balance"].(float64) != 10 || off["note"] != "Mary" {
		t.Fatalf("disabled = %v", off)
	}
	log := e.call("GET", "/admin/v1/audit?action=bonus.payout", e2eAdminToken, nil, http.StatusOK)["items"].([]any)
	if len(log) == 0 || log[0].(map[string]any)["target"] != id {
		t.Fatalf("audit = %v", log)
	}
}

func checkinBody(stage string, lat, lng float64) map[string]any {
	return map[string]any{"stage": stage, "latitude": lat, "longitude": lng, "accuracy_m": 12, "recorded_at": time.Now().UTC()}
}

// approvedTrip publishes a trip two days ahead and approves the passenger's booking on it.
func (e e2e) approvedTrip(driver, passenger string) string {
	e.t.Helper()
	vehicle := e.call("POST", "/v1/me/vehicles", driver, map[string]any{"brand": "Toyota", "model": "Camry",
		"color": "Ak", "plate": "ag 1234", "passenger_seats": 4}, http.StatusCreated)
	departs := time.Now().Add(50 * time.Hour).UTC().Truncate(time.Minute)
	trip := e.call("POST", "/v1/trips", driver, map[string]any{
		"vehicle_id": vehicle["id"], "departs_at": departs, "arrives_at": departs.Add(5 * time.Hour), "seats_total": 3, "price": 150,
		"stops": []map[string]any{{"location_id": "c2000000-0000-4000-8000-000000000001"},
			{"location_id": "c2000000-0000-4000-8000-000000000008"}},
	}, http.StatusCreated)
	id := trip["id"].(string)
	booking := e.call("POST", "/v1/trips/"+id+"/bookings", passenger,
		map[string]any{"pickup_order": 0, "dropoff_order": 1, "seats": 1}, http.StatusCreated)
	e.call("POST", "/v1/bookings/"+booking["id"].(string)+"/approve", driver, nil, http.StatusOK)
	return id
}

// departed moves a trip into the past, as if it left five hours ago.
func (e e2e) departed(tripID string) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), `
		UPDATE trips SET departs_at = now() - interval '5 hours', arrives_at = now() WHERE id = $1::uuid
	`, tripID); err != nil {
		e.t.Fatal(err)
	}
}
