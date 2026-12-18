package ingest

import (
	"errors"
	"net/url"
	"testing"
	"time"
)

func TestParseOsmAnd(t *testing.T) {
	now := time.Date(2026, 12, 18, 14, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		params  url.Values
		wantErr error
		check   func(*testing.T, Reading)
	}{
		{
			name: "full report converts knots to km/h",
			params: url.Values{
				"id": {"karim-phone"}, "lat": {"26.4207"}, "lon": {"50.0888"},
				"timestamp": {itoa(now.Unix())}, "speed": {"10"}, "bearing": {"90"},
				"altitude": {"12"}, "accuracy": {"8"}, "batt": {"77"},
			},
			check: func(t *testing.T, r Reading) {
				if r.DeviceID != "karim-phone" {
					t.Fatalf("device = %q", r.DeviceID)
				}
				if r.Lat != 26.4207 || r.Lon != 50.0888 {
					t.Fatalf("coords = %v,%v", r.Lat, r.Lon)
				}
				// 10 knots is 18.52 km/h. Getting this wrong is a silent 1.852x error.
				if r.SpeedKmh < 18.51 || r.SpeedKmh > 18.53 {
					t.Fatalf("speed = %v km/h, want 18.52", r.SpeedKmh)
				}
				if r.Battery != 77 || r.Accuracy != 8 {
					t.Fatalf("batt/accuracy = %v/%v", r.Battery, r.Accuracy)
				}
				if r.Timestamp != now.Unix() {
					t.Fatalf("timestamp = %d", r.Timestamp)
				}
			},
		},
		{
			name:   "deviceid is accepted as the id field",
			params: url.Values{"deviceid": {"abc123"}, "lat": {"1"}, "lon": {"1"}},
			check:  func(t *testing.T, r Reading) { _ = r },
		},
		{name: "missing id", params: url.Values{"lat": {"1"}, "lon": {"1"}}, wantErr: ErrNoDevice},
		{name: "missing lat", params: url.Values{"id": {"a"}, "lon": {"1"}}, wantErr: ErrBadRequest},
		{name: "lat out of range", params: url.Values{"id": {"a"}, "lat": {"91"}, "lon": {"1"}}, wantErr: ErrBadRequest},
		{name: "lon out of range", params: url.Values{"id": {"a"}, "lat": {"1"}, "lon": {"181"}}, wantErr: ErrBadRequest},
		{name: "null island", params: url.Values{"id": {"a"}, "lat": {"0"}, "lon": {"0"}}, wantErr: ErrBadRequest},
		{name: "non numeric lat", params: url.Values{"id": {"a"}, "lat": {"x"}, "lon": {"1"}}, wantErr: ErrBadRequest},
		{name: "id with spaces", params: url.Values{"id": {"a b"}, "lat": {"1"}, "lon": {"1"}}, wantErr: ErrBadRequest},
		{
			name:    "timestamp far in the future",
			params:  url.Values{"id": {"a"}, "lat": {"1"}, "lon": {"1"}, "timestamp": {itoa(now.Add(48 * time.Hour).Unix())}},
			wantErr: ErrBadRequest,
		},
		{
			name:    "timestamp a month old",
			params:  url.Values{"id": {"a"}, "lat": {"1"}, "lon": {"1"}, "timestamp": {itoa(now.Add(-30 * 24 * time.Hour).Unix())}},
			wantErr: ErrBadRequest,
		},
		{
			name:    "speed above the ceiling",
			params:  url.Values{"id": {"a"}, "lat": {"1"}, "lon": {"1"}, "speed": {"5000"}},
			wantErr: ErrBadRequest,
		},
		{
			name:    "battery out of range",
			params:  url.Values{"id": {"a"}, "lat": {"1"}, "lon": {"1"}, "batt": {"140"}},
			wantErr: ErrBadRequest,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseOsmAnd(tc.params, now)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf []byte
	for v > 0 {
		buf = append([]byte{byte('0' + v%10)}, buf...)
		v /= 10
	}
	if neg {
		return "-" + string(buf)
	}
	return string(buf)
}
