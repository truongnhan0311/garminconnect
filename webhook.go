package garminconnect

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

// ClientIDHeader is the header Garmin adds to every notification.
const ClientIDHeader = "garmin-client-id"

// DefaultMaxPushBytes caps a notification body. Activity details with per-second samples for a
// long ride run to several megabytes.
const DefaultMaxPushBytes = 32 << 20

// Errors returned by the webhook helpers.
var (
	ErrWrongClient    = errors.New("garminconnect: notification is not for this client id")
	ErrNotFromGarmin  = errors.New("garminconnect: notification does not come from a Garmin address")
	ErrPushTooLarge   = errors.New("garminconnect: notification body too large")
	ErrNotPostRequest = errors.New("garminconnect: notification must be a POST")
)

// PushOptions configures [ReadPush].
type PushOptions struct {
	// ClientID is your app's client id. Required: notifications for another id are rejected.
	ClientID string
	// CheckIP rejects requests whose source address is outside Garmin's published ranges.
	// Leave it off for local testing with curl.
	CheckIP bool
	// RemoteIP returns the real client address. The default reads r.RemoteAddr. Behind a reverse
	// proxy, return the address the proxy saw — and only trust forwarding headers set by your
	// own proxy.
	RemoteIP func(r *http.Request) net.IP
	// MaxBytes caps the (decompressed) body. Zero means DefaultMaxPushBytes.
	MaxBytes int64
}

// ReadPush validates a notification request and decodes its body.
//
// Garmin waits at most 30 seconds and retries any non-200 answer, so the usual pattern is:
// call ReadPush, hand the result to a background worker, and answer 200 right away. Answer 200
// even for invalid requests; there is nothing to gain from making Garmin retry them.
func ReadPush(r *http.Request, opts PushOptions) (Push, error) {
	body, err := ReadPushBody(r, opts)
	if err != nil {
		return Push{}, err
	}

	return ParsePush(body)
}

// ReadPushBody validates a notification request and returns its raw (decompressed) body, for
// when you want to store the body before decoding it.
func ReadPushBody(r *http.Request, opts PushOptions) ([]byte, error) {
	if r.Method != http.MethodPost {
		return nil, ErrNotPostRequest
	}
	if err := CheckClientID(r.Header, opts.ClientID); err != nil {
		return nil, err
	}
	if opts.CheckIP {
		remote := opts.RemoteIP
		if remote == nil {
			remote = remoteAddr
		}
		if !FromGarmin(remote(r)) {
			return nil, ErrNotFromGarmin
		}
	}

	limit := opts.MaxBytes
	if limit <= 0 {
		limit = DefaultMaxPushBytes
	}

	var reader io.Reader = r.Body
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		unzipped, err := gzip.NewReader(io.LimitReader(r.Body, limit))
		if err != nil {
			return nil, fmt.Errorf("garminconnect: gzip body: %w", err)
		}
		defer unzipped.Close()
		reader = unzipped
	}

	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, fmt.Errorf("garminconnect: read notification: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, ErrPushTooLarge
	}

	return body, nil
}

// CheckClientID verifies the garmin-client-id header. The client id is public, so this is a
// filter, not authentication; combine it with [FromGarmin].
func CheckClientID(header http.Header, clientID string) error {
	got := strings.TrimSpace(header.Get(ClientIDHeader))
	if clientID == "" || got != clientID {
		return ErrWrongClient
	}

	return nil
}

// garminRanges are the source ranges Garmin publishes for notifications (as of October 2026).
var garminRanges = mustCIDRs(
	"204.77.162.0/23",
	"204.77.163.0/24",
	"98.199.124.0/23",
	"185.132.79.0/24",
	"208.65.206.0/23",
	"185.207.94.0/23",
	"198.233.176.0/24",
)

// FromGarmin reports whether ip is in Garmin's published notification ranges. Pass the real
// connection address, not an X-Forwarded-For value from outside your own proxy.
func FromGarmin(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, network := range garminRanges {
		if network.Contains(ip) {
			return true
		}
	}

	return false
}

func remoteAddr(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}

	return net.ParseIP(host)
}

func mustCIDRs(blocks ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(blocks))
	for _, block := range blocks {
		_, network, err := net.ParseCIDR(block)
		if err != nil {
			panic(err)
		}
		out = append(out, network)
	}

	return out
}
