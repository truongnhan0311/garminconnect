# Tutorial: your first Garmin activity

This walks you from an empty Garmin developer account to a FIT file on your disk, using the
[example server](examples/server). Plan about 30 minutes, plus Garmin's domain review (up to 48
hours) before real notifications arrive.

## 1. Create the app

1. Sign in at [developerportal.garmin.com](https://developerportal.garmin.com) and join the
   Garmin Connect Developer Program.
2. Under **Apps**, create an app:
   - choose data **associated with identifiable users** (you need the user id to match data);
   - enable the **Activity API** (and the **Health API** if you want sleep, HRV and VO2max);
   - set the redirect URL to `https://<your-public-url>/oauth/callback` (step 2 gives you this);
   - give a public website and privacy policy URL — Garmin requires both.
3. Copy the **client id** and **client secret**. Treat the secret like a password.

## 2. Get a public HTTPS address

Garmin only calls HTTPS URLs on standard ports. For local testing, a tunnel is easiest:

```sh
cloudflared tunnel --url http://localhost:8080
# → https://something-random.trycloudflare.com
```

Any tunnel works (ngrok, Tailscale Funnel, …). Use that address as `PUBLIC_URL` below and update
the app's redirect URL to `PUBLIC_URL/oauth/callback`.

## 3. Configure and run the example

```sh
git clone https://github.com/truongnhan0311/garminconnect
cd garminconnect
cp .env.example .env     # then edit .env
go run ./examples/server
```

`.env` needs `GARMIN_CLIENT_ID`, `GARMIN_CLIENT_SECRET` and `PUBLIC_URL`. The server prints the
webhook URL to register in the next step.

## 4. Point Garmin at your webhook

Open the endpoint configuration tool at `https://apis.garmin.com/tools/endpoints` (sign in with the
client id and secret). For each summary type you want, set the URL to `PUBLIC_URL/webhook` and
check **Enabled**. A good start:

- **Activities**, **Activity Details**, **Activity Files**
- **Deregistrations** and **User Permissions** (so you notice when a user leaves)
- optionally **Dailies**, **Sleeps**, **HRV**, **User Metrics**, **Body Comps**

New domains go through a security review that can take 24–48 hours; the tool shows a warning
until it clears.

## 5. Connect your account

Open `PUBLIC_URL/` in a browser and click **Connect a Garmin account**. Sign in to Garmin, allow
access, and you are sent back. The server log shows:

```
connected Garmin user 4aacafe8…
user 4aacafe8… granted [ACTIVITY_EXPORT HEALTH_EXPORT]
```

## 6. Record something

Sync an activity from your device (or upload one on connect.garmin.com). Within minutes:

```
[4aacafe8…] activity 21345678901: ROAD_BIKING Morning Ride, 3600s
[4aacafe8…] details 21345678901: 3600 samples, 2 laps, moving 3410s
[4aacafe8…] saved data/4aacafe8…-21345678901.fit (184523 bytes)
```

The three lines come from three separate notifications; `Key()` ties them together.

## 7. Test without Garmin

You can simulate a notification with curl. Keep `GARMIN_CHECK_IP=false`, and use the user id from
step 5 (data for unknown users is ignored on purpose):

```sh
curl -X POST http://localhost:8080/webhook \
  -H "Content-Type: application/json" \
  -H "garmin-client-id: $GARMIN_CLIENT_ID" \
  -d '{"activities":[{"userId":"<your user id>","summaryId":"1","activityId":1,
       "activityType":"CYCLING","activityName":"Test","startTimeInSeconds":1766620800,
       "startTimeOffsetInSeconds":25200,"durationInSeconds":600}]}'
```

## 8. Disconnect

Enter your user id in the form on `PUBLIC_URL/` and press **Disconnect**. The example calls
`DeleteRegistration`, which Garmin requires whenever your product lets a user disconnect or delete
their account. Garmin then sends a deregistration notification.

## From example to production

The example keeps everything in memory. In a real service:

- **Store tokens encrypted** and keyed by your user and the Garmin user id.
- **Refresh before expiry** (`Token.NeedsRefresh`) and always save the new refresh token.
- **Queue notifications durably** (database or message queue) after `ReadPushBody`, then answer
  200. A crash after answering must not lose data: Garmin will not resend it.
- **Download files immediately** — callback URLs work once and expire after about a day.
- **Turn on `CheckIP`** and pass the real client address through `PushOptions.RemoteIP` if you run
  behind a reverse proxy.
- **Treat repeated records as updates**: Garmin resends days, sleeps and activities as they change.
- **Show your users** what you do with their Garmin data in your privacy policy.
