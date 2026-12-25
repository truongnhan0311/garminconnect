package garminconnect

import (
	"bytes"
	"compress/gzip"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func pushRequest(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(ClientIDHeader, "client-1")
	r.RemoteAddr = "204.77.163.244:44321"

	return r
}

func TestReadPushAcceptsAValidNotification(t *testing.T) {
	push, err := ReadPush(pushRequest(activitiesPush), PushOptions{ClientID: "client-1", CheckIP: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(push.Activities) != 1 {
		t.Fatalf("want one activity, got %+v", push)
	}
}

func TestReadPushRejectsAnotherClient(t *testing.T) {
	r := pushRequest(activitiesPush)
	r.Header.Set(ClientIDHeader, "someone-else")
	if _, err := ReadPush(r, PushOptions{ClientID: "client-1"}); !errors.Is(err, ErrWrongClient) {
		t.Fatalf("want ErrWrongClient, got %v", err)
	}
}

func TestReadPushChecksTheSourceAddress(t *testing.T) {
	r := pushRequest(activitiesPush)
	r.RemoteAddr = "8.8.8.8:1234"
	if _, err := ReadPush(r, PushOptions{ClientID: "client-1", CheckIP: true}); !errors.Is(err, ErrNotFromGarmin) {
		t.Fatalf("want ErrNotFromGarmin, got %v", err)
	}
	// Without CheckIP (local testing) the address is not checked.
	if _, err := ReadPush(pushRequest(activitiesPush), PushOptions{ClientID: "client-1"}); err != nil {
		t.Fatal(err)
	}
	// Behind a proxy, RemoteIP supplies the real address.
	r = pushRequest(activitiesPush)
	r.RemoteAddr = "127.0.0.1:5000"
	opts := PushOptions{ClientID: "client-1", CheckIP: true, RemoteIP: func(*http.Request) net.IP { return net.ParseIP("198.233.176.9") }}
	if _, err := ReadPush(r, opts); err != nil {
		t.Fatalf("RemoteIP must be used: %v", err)
	}
}

func TestReadPushHandlesGzip(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(filesPush))
	_ = zw.Close()

	r := httptest.NewRequest(http.MethodPost, "/webhook", &buf)
	r.Header.Set(ClientIDHeader, "client-1")
	r.Header.Set("Content-Encoding", "gzip")
	push, err := ReadPush(r, PushOptions{ClientID: "client-1"})
	if err != nil || len(push.ActivityFiles) != 1 {
		t.Fatalf("gzip body: %+v, %v", push, err)
	}
}

func TestReadPushLimitsTheBody(t *testing.T) {
	if _, err := ReadPush(pushRequest(detailsPush), PushOptions{ClientID: "client-1", MaxBytes: 100}); !errors.Is(err, ErrPushTooLarge) {
		t.Fatalf("want ErrPushTooLarge, got %v", err)
	}
}

func TestReadPushOnlyAcceptsPost(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/webhook", nil)
	r.Header.Set(ClientIDHeader, "client-1")
	if _, err := ReadPush(r, PushOptions{ClientID: "client-1"}); !errors.Is(err, ErrNotPostRequest) {
		t.Fatalf("want ErrNotPostRequest, got %v", err)
	}
}

func TestFromGarmin(t *testing.T) {
	for ip, want := range map[string]bool{
		"204.77.163.244": true,
		"204.77.162.1":   true,
		"198.233.176.10": true,
		"8.8.8.8":        false,
		"127.0.0.1":      false,
		"::1":            false,
	} {
		if got := FromGarmin(net.ParseIP(ip)); got != want {
			t.Errorf("%s: %v, want %v", ip, got, want)
		}
	}
	if FromGarmin(nil) {
		t.Error("nil is not Garmin")
	}
}

func TestCheckClientID(t *testing.T) {
	header := http.Header{}
	header.Set("Garmin-Client-Id", "client-1")
	if err := CheckClientID(header, "client-1"); err != nil {
		t.Fatal(err)
	}
	if err := CheckClientID(header, "other"); !errors.Is(err, ErrWrongClient) {
		t.Fatalf("another client must be rejected: %v", err)
	}
	if err := CheckClientID(http.Header{}, "client-1"); !errors.Is(err, ErrWrongClient) {
		t.Fatalf("a missing header must be rejected: %v", err)
	}
	if err := CheckClientID(header, ""); !errors.Is(err, ErrWrongClient) {
		t.Fatalf("an unconfigured client id accepts nothing: %v", err)
	}
}
