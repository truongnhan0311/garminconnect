# garminconnect

[![Go Reference](https://pkg.go.dev/badge/github.com/truongnhan0311/garminconnect.svg)](https://pkg.go.dev/github.com/truongnhan0311/garminconnect)
[![test](https://github.com/truongnhan0311/garminconnect/actions/workflows/test.yml/badge.svg)](https://github.com/truongnhan0311/garminconnect/actions/workflows/test.yml)

A small Go client for the **Garmin Connect Developer Program** (Activity API and Health API).
Standard library only, no dependencies.

- **OAuth 2.0 with PKCE**: consent URL, code exchange, token refresh.
- **User endpoints**: user id, granted permissions, delete registration.
- **Push notifications**: validate a webhook request (client id, Garmin IP ranges, gzip, size
  limit) and decode activities, activity details, activity files, dailies, sleep, HRV, user
  metrics (including cycling VO2max), body composition, deregistrations and permission changes.
- **Activity files**: download the original FIT file from a callback URL, refusing any URL that
  is not Garmin's.

```sh
go get github.com/truongnhan0311/garminconnect
```

New to the program? Read **[TUTORIAL.md](TUTORIAL.md)**: it goes from creating the app to receiving
your first FIT file with the [example server](examples/server).

## Before you start

You need a Garmin Connect Developer Program app (client id and secret) from
[developerportal.garmin.com](https://developerportal.garmin.com). Garmin's API documentation is
available to program members inside the portal.

Things that shape every integration:

- **Data is pushed to you.** With Starter access, Garmin POSTs the data itself to your webhook.
  There is no polling and no history from before the user connected (both are Enterprise
  features). This package has no "list activities" call for that reason.
- **Answer 200 within 30 seconds, then process.** Garmin retries non-200 answers hourly for days.
- **Notifications are not signed.** Check the client id header and the source IP, and only accept
  user ids that belong to connections you created.
- **One activity arrives in several notifications** (summary, details, file), each with its own
  summary id. Join them with `Key()`.
- **Summaries have no power data.** Power is in the detail samples and in the FIT file.
- **A file URL works once and for about a day.** Save the file as soon as you download it.
- **Refresh tokens rotate.** Every refresh returns a new refresh token; store it.
- **Disconnect and account deletion must call `DeleteRegistration`.**
- **Never ship the client secret** in a mobile app or web page. Token calls run on your server.

## Usage

### Connect a user

```go
client := garminconnect.New(garminconnect.Config{
	ClientID:     os.Getenv("GARMIN_CLIENT_ID"),
	ClientSecret: os.Getenv("GARMIN_CLIENT_SECRET"),
})

// Start: remember the verifier on the server, keyed by state.
verifier, _ := garminconnect.NewVerifier()
http.Redirect(w, r, client.AuthURL(state, redirectURI, verifier), http.StatusFound)

// Callback (?code=…&state=…):
token, err := client.Exchange(ctx, code, verifier, redirectURI)
userID, err := client.UserID(ctx, token.AccessToken) // notifications only carry this id
```

### Receive notifications

```go
http.HandleFunc("/garmin/webhook", func(w http.ResponseWriter, r *http.Request) {
	push, err := garminconnect.ReadPush(r, garminconnect.PushOptions{
		ClientID: clientID,
		CheckIP:  true,
	})
	w.WriteHeader(http.StatusOK) // always 200
	if err != nil {
		return
	}
	go handle(push) // better: enqueue in a durable queue
})

func handle(push garminconnect.Push) {
	for _, a := range push.Activities {
		// a.UserID, a.Key(), a.ActivityType, a.DurationInSeconds, a.DistanceInMeters, …
	}
	for _, d := range push.ActivityDetails {
		// d.Samples[i].PowerInWatts, HeartRate, LatitudeInDegree, …; d.MovingSeconds()
	}
	for _, f := range push.ActivityFiles {
		file, err := client.DownloadFile(ctx, f.CallbackURL, accessTokenFor(f.UserID))
		// save file.Data now: the URL will not work again
	}
	for _, gone := range push.Deregistrations {
		// the user disconnected in Garmin Connect: forget their tokens
	}
}
```

Behind a reverse proxy, `r.RemoteAddr` is the proxy. Pass the real address with
`PushOptions.RemoteIP`, and only trust a forwarding header that your own proxy sets.

### Keep tokens fresh

```go
if token.NeedsRefresh(time.Now()) {
	token, err = client.Refresh(ctx, token.RefreshToken)
	// store the whole new token, including the new refresh token
}
```

### Disconnect

```go
err := client.DeleteRegistration(ctx, token.AccessToken)
```

## Errors

| Error | Meaning | What to do |
|---|---|---|
| `ErrUnauthorized` | token rejected (401) | refresh, then retry; reconnect if refresh fails |
| `ErrConsentRevoked` | access removed (403) | mark the connection as disconnected |
| `ErrPermissionMissing` | data type not granted (412) | ask the user to enable it in Garmin Connect |
| `ErrFileGone` | file already downloaded or expired (410) | nothing to retry |
| `ErrForeignURL` | callback URL is not Garmin's | ignore the notification |
| `*APIError` | any other status, with Garmin's message | log it |

Errors never contain tokens or the client secret.

## Development

```sh
go test -race ./...
go vet ./...
```

The package is tested against fake servers; it has not been certified by Garmin. Field names
and endpoints follow Garmin's developer documentation as of October 2026. Issues and pull
requests are welcome.

## License

[MIT](LICENSE). Not affiliated with or endorsed by Garmin. Garmin and Garmin Connect are
trademarks of Garmin Ltd. or its subsidiaries.
