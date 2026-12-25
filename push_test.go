package garminconnect

import (
	"errors"
	"sort"
	"testing"
)

// Sample bodies are hand-written for these tests, shaped like real notifications.
const activitiesPush = `{"activities":[{
	"userId":"u-1","summaryId":"7001","activityId":7001,
	"activityType":"ROAD_BIKING","activityName":"Morning Ride",
	"startTimeInSeconds":1766620800,"startTimeOffsetInSeconds":25200,"durationInSeconds":3600,
	"distanceInMeters":30000.5,"averageHeartRateInBeatsPerMinute":142,"maxHeartRateInBeatsPerMinute":171.0,
	"averageBikeCadenceInRoundsPerMinute":88.4,"activeKilocalories":"650","deviceName":"Edge 840",
	"totalElevationGainInMeters":120
}]}`

const detailsPush = `{"activityDetails":[{
	"userId":"u-1","summaryId":"7001-detail","activityId":"7001",
	"summary":{"activityType":"ROAD_BIKING","startTimeInSeconds":1766620800.0,"startTimeOffsetInSeconds":25200,"durationInSeconds":3600},
	"samples":[
		{"startTimeInSeconds":1766620800,"powerInWatts":210.0,"heartRate":120,"bikeCadenceInRPM":85,"latitudeInDegree":10.88,"longitudeInDegree":106.59,"airTemperatureCelcius":29.5,"movingDurationInSeconds":0},
		{"startTimeInSeconds":1766620801,"powerInWatts":215,"heartRate":121,"movingDurationInSeconds":1},
		{"startTimeInSeconds":1766624399,"powerInWatts":0,"movingDurationInSeconds":3410}
	],
	"laps":[{"startTimeInSeconds":1766620800},{"startTimeInSeconds":1766622600}]
}]}`

const filesPush = `{"activityFiles":[{
	"userId":"u-1","summaryId":"9001-file","activityId":7001,"fileType":"FIT",
	"callbackURL":"https://apis.garmin.com/wellness-api/rest/activityFile?id=9001&token=t",
	"activityType":"ROAD_BIKING","startTimeInSeconds":1766620800,"manual":false
}]}`

func TestParseActivities(t *testing.T) {
	push, err := ParsePush([]byte(activitiesPush))
	if err != nil {
		t.Fatal(err)
	}
	if len(push.Activities) != 1 || push.Count() != 1 {
		t.Fatalf("want one activity, got %+v", push)
	}
	a := push.Activities[0]
	if a.Key() != "7001" || a.UserID != "u-1" || a.ActivityName != "Morning Ride" || a.DeviceName != "Edge 840" {
		t.Fatalf("decoded %+v", a)
	}
	if a.Offset() != "+07:00" || a.DurationInSeconds != 3600 || a.StartTimeInSeconds != 1766620800 {
		t.Fatalf("times %+v", a)
	}
	if a.ActiveKilocalories == nil || *a.ActiveKilocalories != 650 {
		t.Fatalf("calories sent as a string must decode: %v", a.ActiveKilocalories)
	}
	if a.MaxHeartRateInBeatsPerMinute == nil || *a.MaxHeartRateInBeatsPerMinute != 171 {
		t.Fatal("max heart rate sent as a float must decode")
	}
}

func TestDetailsAndFilesShareTheActivityKey(t *testing.T) {
	details, err := ParsePush([]byte(detailsPush))
	if err != nil {
		t.Fatal(err)
	}
	d := details.ActivityDetails[0]
	if d.Key() != "7001" || len(d.Samples) != 3 || len(d.Laps) != 2 {
		t.Fatalf("details %+v", d)
	}
	if d.Summary.StartTimeInSeconds != 1766620800 {
		t.Fatalf("a float start time must decode: %v", d.Summary.StartTimeInSeconds)
	}
	if s := d.Samples[0]; s.PowerInWatts == nil || *s.PowerInWatts != 210 || s.AirTemperatureCelsius == nil {
		t.Fatalf("sample %+v", s)
	}
	if d.Samples[2].HeartRate != nil {
		t.Fatal("a missing channel must be nil, not zero")
	}
	if moving, ok := d.MovingSeconds(); !ok || moving != 3410 {
		t.Fatalf("moving time = %d, %v", moving, ok)
	}

	files, err := ParsePush([]byte(filesPush))
	if err != nil {
		t.Fatal(err)
	}
	if f := files.ActivityFiles[0]; f.Key() != "7001" || f.FileType != "FIT" || f.CallbackURL == "" {
		t.Fatalf("file %+v", f)
	}
}

func TestMovingSecondsWithoutData(t *testing.T) {
	if _, ok := (ActivityDetail{Samples: []Sample{{}}}).MovingSeconds(); ok {
		t.Fatal("no moving duration means ok=false")
	}
}

func TestKeyFallsBackToSummaryIDWithoutSuffix(t *testing.T) {
	if got := (ActivityDetail{SummaryID: "55-detail"}).Key(); got != "55" {
		t.Errorf("detail: %s", got)
	}
	if got := (ActivityFile{SummaryID: "55-file"}).Key(); got != "55" {
		t.Errorf("file: %s", got)
	}
	if got := (ActivityDetail{Summary: ActivitySummary{ActivityID: "66"}}).Key(); got != "66" {
		t.Errorf("detail via nested summary: %s", got)
	}
}

func TestParseHealthAndUserNotifications(t *testing.T) {
	body := `{
		"dailies":[{"userId":"u-1","summaryId":"d1","calendarDate":"2026-12-25","restingHeartRateInBeatsPerMinute":48}],
		"sleeps":[{"userId":"u-1","summaryId":"s1","calendarDate":"2026-12-25","durationInSeconds":27000,"validation":"ENHANCED_FINAL","overallSleepScore":{"value":82,"qualifierKey":"GOOD"}}],
		"hrv":[{"userId":"u-1","summaryId":"h1","calendarDate":"2026-12-25","lastNightAvg":61,"startTimeInSeconds":1766600000.0}],
		"userMetrics":[{"userId":"u-2","summaryId":"m1","calendarDate":"2026-12-25","vo2Max":55.0,"vo2MaxCycling":60.0}],
		"bodyComps":[{"userId":"u-1","summaryId":"b1","measurementTimeInSeconds":1766600000,"weightInGrams":68500}],
		"deregistrations":[{"userId":"u-3"}],
		"userPermissionsChange":[{"userId":"u-1","permissions":["ACTIVITY_EXPORT"],"changeTimeInSeconds":1766600000}],
		"epochs":[{"userId":"u-1"}]
	}`
	push, err := ParsePush([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if *push.Dailies[0].RestingHeartRateInBeatsPerMinute != 48 {
		t.Error("resting heart rate")
	}
	if s := push.Sleeps[0]; *s.OverallSleepScore.Value != 82 || s.OverallSleepScore.QualifierKey != "GOOD" {
		t.Error("sleep score")
	}
	if *push.HRV[0].LastNightAvg != 61 || push.HRV[0].StartTimeInSeconds != 1766600000 {
		t.Error("hrv")
	}
	if *push.UserMetrics[0].Vo2MaxCycling != 60 {
		t.Error("cycling vo2max")
	}
	if *push.BodyComps[0].WeightInGrams != 68500 {
		t.Error("weight")
	}
	change := push.UserPermissionsChange[0]
	if !change.Has(PermissionActivityExport) || change.Has(PermissionHealthExport) {
		t.Error("remaining permissions")
	}
	if len(push.Unknown) != 1 || push.Unknown[0] != "epochs" {
		t.Errorf("unknown keys %v", push.Unknown)
	}
	ids := push.UserIDs()
	sort.Strings(ids)
	if len(ids) != 3 || ids[0] != "u-1" || ids[1] != "u-2" || ids[2] != "u-3" {
		t.Errorf("user ids %v", ids)
	}
}

func TestParseRejectsGarbageAndEmpty(t *testing.T) {
	if _, err := ParsePush([]byte(`[1,2]`)); err == nil {
		t.Error("an array is not a notification")
	}
	if _, err := ParsePush([]byte(`{}`)); !errors.Is(err, ErrEmptyPush) {
		t.Errorf("empty object: %v", err)
	}
	if _, err := ParsePush([]byte(`{"activities":[{"durationInSeconds":"abc"}]}`)); err == nil {
		t.Error("a broken number must fail")
	}
}

func TestIDAndIntAreTolerant(t *testing.T) {
	push, err := ParsePush([]byte(`{"activities":[{"summaryId":12,"activityId":null,"durationInSeconds":null,"activeKilocalories":""}]}`))
	if err != nil {
		t.Fatal(err)
	}
	a := push.Activities[0]
	if a.SummaryID != "12" || a.ActivityID != "" || a.DurationInSeconds != 0 || a.Key() != "12" {
		t.Fatalf("decoded %+v", a)
	}
	if a.ActiveKilocalories == nil || *a.ActiveKilocalories != 0 {
		t.Fatalf("empty string number: %v", a.ActiveKilocalories)
	}
}

func TestFormatOffset(t *testing.T) {
	for in, want := range map[int]string{0: "+00:00", 25200: "+07:00", -18000: "-05:00", 19800: "+05:30", -34200: "-09:30"} {
		if got := FormatOffset(in); got != want {
			t.Errorf("%d: %s, want %s", in, got, want)
		}
	}
}
