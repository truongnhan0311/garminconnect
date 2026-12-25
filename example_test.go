package garminconnect_test

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"

	"github.com/truongnhan0311/garminconnect"
)

// Connecting a user: send them to the consent page, then exchange the code on your callback.
func Example_oauth() {
	client := garminconnect.New(garminconnect.Config{
		ClientID:     os.Getenv("GARMIN_CLIENT_ID"),
		ClientSecret: os.Getenv("GARMIN_CLIENT_SECRET"),
	})

	// 1. Start: keep the verifier on the server, keyed by state.
	verifier, err := garminconnect.NewVerifier()
	if err != nil {
		log.Fatal(err)
	}
	consentURL := client.AuthURL("random-state", "https://example.com/garmin/callback", verifier)
	_ = consentURL // redirect the user's browser here

	// 2. Callback: Garmin redirects back with ?code=…&state=…
	handleCallback := func(code string) error {
		token, err := client.Exchange(context.Background(), code, verifier, "https://example.com/garmin/callback")
		if err != nil {
			return err
		}
		userID, err := client.UserID(context.Background(), token.AccessToken)
		if err != nil {
			return err
		}
		// Store userID with the encrypted tokens: notifications only carry the user id.
		fmt.Println("connected", userID)

		return nil
	}
	_ = handleCallback
}

// Receiving notifications: validate, answer 200 at once, process in the background.
func ExampleReadPush() {
	clientID := os.Getenv("GARMIN_CLIENT_ID")

	http.HandleFunc("/garmin/webhook", func(w http.ResponseWriter, r *http.Request) {
		push, err := garminconnect.ReadPush(r, garminconnect.PushOptions{ClientID: clientID, CheckIP: true})
		w.WriteHeader(http.StatusOK) // always 200, or Garmin retries for days
		if err != nil {
			log.Printf("ignored notification: %v", err)

			return
		}
		go func() {
			for _, activity := range push.Activities {
				log.Printf("user %s: %s (%s)", activity.UserID, activity.ActivityName, activity.Key())
			}
		}()
	})
}

func ExampleParsePush() {
	body := []byte(`{"activities":[{"userId":"u-1","summaryId":"7001","activityId":7001,
		"activityType":"ROAD_BIKING","startTimeInSeconds":1766620800,"startTimeOffsetInSeconds":25200,
		"durationInSeconds":3600,"distanceInMeters":30000}]}`)

	push, err := garminconnect.ParsePush(body)
	if err != nil {
		log.Fatal(err)
	}
	a := push.Activities[0]
	fmt.Println(a.Key(), a.ActivityType, a.DurationInSeconds, a.Offset())
	// Output: 7001 ROAD_BIKING 3600 +07:00
}
