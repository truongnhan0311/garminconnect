package garminconnect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Push is the body of one notification. Usually only one list is set; the others are empty.
type Push struct {
	// Activity API
	Activities                []ActivitySummary `json:"activities"`
	ManuallyUpdatedActivities []ActivitySummary `json:"manuallyUpdatedActivities"`
	ActivityDetails           []ActivityDetail  `json:"activityDetails"`
	ActivityFiles             []ActivityFile    `json:"activityFiles"`

	// Health API
	Dailies     []Daily       `json:"dailies"`
	Sleeps      []Sleep       `json:"sleeps"`
	HRV         []HRV         `json:"hrv"`
	UserMetrics []UserMetrics `json:"userMetrics"`
	BodyComps   []BodyComp    `json:"bodyComps"`

	// Users
	Deregistrations       []Deregistration    `json:"deregistrations"`
	UserPermissionsChange []PermissionsChange `json:"userPermissionsChange"`

	// Unknown lists top-level keys this package does not decode (for example epochs or
	// stressDetails), so you can log them instead of dropping them silently.
	Unknown []string `json:"-"`
}

var knownPushKeys = map[string]bool{
	"activities": true, "manuallyUpdatedActivities": true, "activityDetails": true, "activityFiles": true,
	"dailies": true, "sleeps": true, "hrv": true, "userMetrics": true, "bodyComps": true,
	"deregistrations": true, "userPermissionsChange": true,
}

// ErrEmptyPush means the body was valid JSON but contained nothing.
var ErrEmptyPush = errors.New("garminconnect: notification has no entries")

// ParsePush decodes a notification body. Unknown keys do not fail decoding; they are listed in
// Push.Unknown.
func ParsePush(body []byte) (Push, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(body, &keys); err != nil {
		return Push{}, fmt.Errorf("garminconnect: notification is not a JSON object: %w", err)
	}

	var push Push
	if err := json.Unmarshal(body, &push); err != nil {
		return Push{}, fmt.Errorf("garminconnect: decode notification: %w", err)
	}
	for key := range keys {
		if !knownPushKeys[key] {
			push.Unknown = append(push.Unknown, key)
		}
	}
	if push.Count() == 0 && len(push.Unknown) == 0 {
		return push, ErrEmptyPush
	}

	return push, nil
}

// Count returns the number of decoded entries.
func (p Push) Count() int {
	return len(p.Activities) + len(p.ManuallyUpdatedActivities) + len(p.ActivityDetails) + len(p.ActivityFiles) +
		len(p.Dailies) + len(p.Sleeps) + len(p.HRV) + len(p.UserMetrics) + len(p.BodyComps) +
		len(p.Deregistrations) + len(p.UserPermissionsChange)
}

// UserIDs returns every distinct user id in the notification, so you can look up connections
// in one query.
func (p Push) UserIDs() []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, x := range p.Activities {
		add(x.UserID)
	}
	for _, x := range p.ManuallyUpdatedActivities {
		add(x.UserID)
	}
	for _, x := range p.ActivityDetails {
		add(x.UserID)
	}
	for _, x := range p.ActivityFiles {
		add(x.UserID)
	}
	for _, x := range p.Dailies {
		add(x.UserID)
	}
	for _, x := range p.Sleeps {
		add(x.UserID)
	}
	for _, x := range p.HRV {
		add(x.UserID)
	}
	for _, x := range p.UserMetrics {
		add(x.UserID)
	}
	for _, x := range p.BodyComps {
		add(x.UserID)
	}
	for _, x := range p.Deregistrations {
		add(x.UserID)
	}
	for _, x := range p.UserPermissionsChange {
		add(x.UserID)
	}

	return out
}

// --- Activity API ------------------------------------------------------------

// ActivitySummary is the summary of one activity. Nil pointers mean Garmin did not send the
// value. Summaries carry no power data; power is in ActivityDetail samples and in the FIT file.
type ActivitySummary struct {
	UserID       string `json:"userId"`
	SummaryID    ID     `json:"summaryId"`
	ActivityID   ID     `json:"activityId"`
	ActivityName string `json:"activityName"`
	ActivityType string `json:"activityType"`
	DeviceName   string `json:"deviceName"`

	StartTimeInSeconds       Int `json:"startTimeInSeconds"`
	StartTimeOffsetInSeconds Int `json:"startTimeOffsetInSeconds"`
	DurationInSeconds        Int `json:"durationInSeconds"`

	DistanceInMeters           *float64 `json:"distanceInMeters"`
	TotalElevationGainInMeters *float64 `json:"totalElevationGainInMeters"`
	TotalElevationLossInMeters *float64 `json:"totalElevationLossInMeters"`
	ActiveKilocalories         *Int     `json:"activeKilocalories"`

	AverageHeartRateInBeatsPerMinute    *float64 `json:"averageHeartRateInBeatsPerMinute"`
	MaxHeartRateInBeatsPerMinute        *float64 `json:"maxHeartRateInBeatsPerMinute"`
	AverageBikeCadenceInRoundsPerMinute *float64 `json:"averageBikeCadenceInRoundsPerMinute"`
	MaxBikeCadenceInRoundsPerMinute     *float64 `json:"maxBikeCadenceInRoundsPerMinute"`
	AverageSpeedInMetersPerSecond       *float64 `json:"averageSpeedInMetersPerSecond"`
	MaxSpeedInMetersPerSecond           *float64 `json:"maxSpeedInMetersPerSecond"`

	StartingLatitudeInDegree  *float64 `json:"startingLatitudeInDegree"`
	StartingLongitudeInDegree *float64 `json:"startingLongitudeInDegree"`

	IsParent        bool `json:"isParent"`
	ParentSummaryID ID   `json:"parentSummaryId"`
	Manual          bool `json:"manual"`
	IsWebUpload     bool `json:"isWebUpload"`
}

// Key identifies the activity across summary, details and file notifications: the activity id
// when present, otherwise the summary id without its "-detail" or "-file" suffix.
func (s ActivitySummary) Key() string { return activityKey(s.ActivityID, s.SummaryID) }

// Offset is the device display offset as "+07:00". It is not a real time zone: users can set
// their device clock by hand.
func (s ActivitySummary) Offset() string { return FormatOffset(int(s.StartTimeOffsetInSeconds)) }

// ActivityDetail is the detailed record of one activity: the nested summary, samples over time
// and lap start times. Samples may be sparser than one per second; a value holds until the next
// sample. Activities longer than 24 hours have no details, only a file.
type ActivityDetail struct {
	UserID     string          `json:"userId"`
	SummaryID  ID              `json:"summaryId"`
	ActivityID ID              `json:"activityId"`
	Summary    ActivitySummary `json:"summary"`
	Samples    []Sample        `json:"samples"`
	Laps       []Lap           `json:"laps"`
}

// Key identifies the activity (see [ActivitySummary.Key]).
func (d ActivityDetail) Key() string {
	if key := activityKey(d.ActivityID, d.SummaryID); key != "" {
		return key
	}

	return d.Summary.Key()
}

// MovingSeconds returns the moving time of the whole activity: the largest cumulative
// movingDurationInSeconds among the samples. ok is false when no sample has it.
func (d ActivityDetail) MovingSeconds() (seconds int, ok bool) {
	best := 0.0
	for _, sample := range d.Samples {
		if sample.MovingDurationInSeconds != nil && *sample.MovingDurationInSeconds >= best {
			best, ok = *sample.MovingDurationInSeconds, true
		}
	}

	return int(math.Round(best)), ok
}

// Sample is one point of an activity's details. Nil means the channel has no value there.
type Sample struct {
	StartTimeInSeconds Int `json:"startTimeInSeconds"`

	LatitudeInDegree  *float64 `json:"latitudeInDegree"`
	LongitudeInDegree *float64 `json:"longitudeInDegree"`
	ElevationInMeters *float64 `json:"elevationInMeters"`
	// AirTemperatureCelsius maps Garmin's field name, which is spelled "Celcius".
	AirTemperatureCelsius *float64 `json:"airTemperatureCelcius"`

	HeartRate             *float64 `json:"heartRate"`
	SpeedMetersPerSecond  *float64 `json:"speedMetersPerSecond"`
	PowerInWatts          *float64 `json:"powerInWatts"`
	BikeCadenceInRPM      *float64 `json:"bikeCadenceInRPM"`
	StepsPerMinute        *float64 `json:"stepsPerMinute"`
	TotalDistanceInMeters *float64 `json:"totalDistanceInMeters"`

	TimerDurationInSeconds  *float64 `json:"timerDurationInSeconds"`
	ClockDurationInSeconds  *float64 `json:"clockDurationInSeconds"`
	MovingDurationInSeconds *float64 `json:"movingDurationInSeconds"`
}

// Lap marks the start of a lap (manual or auto lap).
type Lap struct {
	StartTimeInSeconds Int `json:"startTimeInSeconds"`
}

// ActivityFile announces an original activity file (usually FIT, rarely TCX or GPX).
// Download it with [Client.DownloadFile]; the URL works once and expires after about a day.
type ActivityFile struct {
	UserID              string `json:"userId"`
	SummaryID           ID     `json:"summaryId"`
	ActivityID          ID     `json:"activityId"`
	FileType            string `json:"fileType"`
	CallbackURL         string `json:"callbackURL"`
	ActivityType        string `json:"activityType"`
	ActivityName        string `json:"activityName"`
	ActivityDescription string `json:"activityDescription"`
	DeviceName          string `json:"deviceName"`
	StartTimeInSeconds  Int    `json:"startTimeInSeconds"`
	Manual              bool   `json:"manual"`
}

// Key identifies the activity (see [ActivitySummary.Key]).
func (f ActivityFile) Key() string { return activityKey(f.ActivityID, f.SummaryID) }

func activityKey(activityID, summaryID ID) string {
	if activityID != "" {
		return string(activityID)
	}
	key := string(summaryID)
	for _, suffix := range []string{"-detail", "-file"} {
		key = strings.TrimSuffix(key, suffix)
	}

	return key
}

// --- Health API --------------------------------------------------------------

// Daily summarises one day. The same day arrives again as the user syncs; the latest wins.
type Daily struct {
	UserID                   string `json:"userId"`
	SummaryID                ID     `json:"summaryId"`
	CalendarDate             string `json:"calendarDate"`
	StartTimeInSeconds       Int    `json:"startTimeInSeconds"`
	StartTimeOffsetInSeconds Int    `json:"startTimeOffsetInSeconds"`
	DurationInSeconds        Int    `json:"durationInSeconds"`

	Steps                            *Int `json:"steps"`
	ActiveKilocalories               *Int `json:"activeKilocalories"`
	BmrKilocalories                  *Int `json:"bmrKilocalories"`
	MinHeartRateInBeatsPerMinute     *Int `json:"minHeartRateInBeatsPerMinute"`
	MaxHeartRateInBeatsPerMinute     *Int `json:"maxHeartRateInBeatsPerMinute"`
	RestingHeartRateInBeatsPerMinute *Int `json:"restingHeartRateInBeatsPerMinute"`
	AverageStressLevel               *Int `json:"averageStressLevel"`
	BodyBatteryChargedValue          *Int `json:"bodyBatteryChargedValue"`
	BodyBatteryDrainedValue          *Int `json:"bodyBatteryDrainedValue"`
}

// Sleep is one sleep period, usually across midnight. A later record with the same start
// replaces an earlier one.
type Sleep struct {
	UserID                      string `json:"userId"`
	SummaryID                   ID     `json:"summaryId"`
	CalendarDate                string `json:"calendarDate"`
	StartTimeInSeconds          Int    `json:"startTimeInSeconds"`
	StartTimeOffsetInSeconds    Int    `json:"startTimeOffsetInSeconds"`
	DurationInSeconds           Int    `json:"durationInSeconds"`
	DeepSleepDurationInSeconds  *Int   `json:"deepSleepDurationInSeconds"`
	LightSleepDurationInSeconds *Int   `json:"lightSleepDurationInSeconds"`
	RemSleepInSeconds           *Int   `json:"remSleepInSeconds"`
	AwakeDurationInSeconds      *Int   `json:"awakeDurationInSeconds"`
	// Validation tells how the sleep was recorded (MANUAL, DEVICE, OFF_WRIST, AUTO_FINAL, …).
	// New values may appear: filter out the ones you do not want instead of allow-listing.
	Validation        string      `json:"validation"`
	OverallSleepScore *SleepScore `json:"overallSleepScore"`
}

// SleepScore is the overall sleep score (0–100) with Garmin's label (EXCELLENT, GOOD, FAIR,
// POOR). If you show the label, use Garmin's wording.
type SleepScore struct {
	Value        *Int   `json:"value"`
	QualifierKey string `json:"qualifierKey"`
}

// HRV is overnight heart rate variability.
type HRV struct {
	UserID                   string `json:"userId"`
	SummaryID                ID     `json:"summaryId"`
	CalendarDate             string `json:"calendarDate"`
	StartTimeInSeconds       Int    `json:"startTimeInSeconds"`
	StartTimeOffsetInSeconds Int    `json:"startTimeOffsetInSeconds"`
	DurationInSeconds        Int    `json:"durationInSeconds"`
	LastNightAvg             *Int   `json:"lastNightAvg"`
	LastNight5MinHigh        *Int   `json:"lastNight5MinHigh"`
}

// UserMetrics are Garmin's own per-day estimates, including cycling VO2max.
type UserMetrics struct {
	UserID        string   `json:"userId"`
	SummaryID     ID       `json:"summaryId"`
	CalendarDate  string   `json:"calendarDate"`
	Vo2Max        *float64 `json:"vo2Max"`
	Vo2MaxCycling *float64 `json:"vo2MaxCycling"`
	FitnessAge    *Int     `json:"fitnessAge"`
	Enhanced      *bool    `json:"enhanced"`
}

// BodyComp is one body composition measurement (manual entry or an Index scale).
type BodyComp struct {
	UserID                         string   `json:"userId"`
	SummaryID                      ID       `json:"summaryId"`
	MeasurementTimeInSeconds       Int      `json:"measurementTimeInSeconds"`
	MeasurementTimeOffsetInSeconds Int      `json:"measurementTimeOffsetInSeconds"`
	WeightInGrams                  *Int     `json:"weightInGrams"`
	BodyFatInPercent               *float64 `json:"bodyFatInPercent"`
	BodyMassIndex                  *float64 `json:"bodyMassIndex"`
	MuscleMassInGrams              *Int     `json:"muscleMassInGrams"`
	BoneMassInGrams                *Int     `json:"boneMassInGrams"`
	BodyWaterInPercent             *float64 `json:"bodyWaterInPercent"`
}

// --- Users -------------------------------------------------------------------

// Deregistration means the user disconnected (in Garmin Connect, or after DeleteRegistration).
type Deregistration struct {
	UserID string `json:"userId"`
}

// PermissionsChange means the user changed permissions after connecting. Permissions lists the
// permissions the user still grants.
type PermissionsChange struct {
	UserID              string   `json:"userId"`
	SummaryID           ID       `json:"summaryId"`
	Permissions         []string `json:"permissions"`
	ChangeTimeInSeconds Int      `json:"changeTimeInSeconds"`
}

// Has reports whether a permission is still granted.
func (p PermissionsChange) Has(permission string) bool {
	for _, item := range p.Permissions {
		if strings.EqualFold(item, permission) {
			return true
		}
	}

	return false
}

// Common permission names.
const (
	PermissionActivityExport = "ACTIVITY_EXPORT"
	PermissionHealthExport   = "HEALTH_EXPORT"
)

// --- Tolerant scalar types ---------------------------------------------------

// ID is an identifier Garmin may send as a string or as a number. It is always kept as a string.
type ID string

// UnmarshalJSON accepts "123", 123 or null.
func (id *ID) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || string(data) == "null" {
		*id = ""

		return nil
	}
	if data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*id = ID(strings.TrimSpace(text))

		return nil
	}
	var number json.Number
	if err := json.Unmarshal(data, &number); err != nil {
		return fmt.Errorf("garminconnect: id is neither a string nor a number: %s", data)
	}
	*id = ID(number.String())

	return nil
}

// Int is a tolerant integer: it accepts 64, 64.0, "64" or null. Garmin documents some fields as
// integers in one place and floats in another; one mistyped field must not lose a whole
// notification.
type Int int64

// UnmarshalJSON accepts a number (rounded) or a numeric string.
func (n *Int) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || string(data) == "null" {
		*n = 0

		return nil
	}
	text := string(data)
	if data[0] == '"' {
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		text = strings.TrimSpace(text)
		if text == "" {
			*n = 0

			return nil
		}
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("garminconnect: not a number: %s", data)
	}
	*n = Int(math.Round(value))

	return nil
}

// FormatOffset formats an offset in seconds as "+07:00" or "-05:30".
func FormatOffset(offsetSec int) string {
	sign := "+"
	if offsetSec < 0 {
		sign = "-"
		offsetSec = -offsetSec
	}

	return fmt.Sprintf("%s%02d:%02d", sign, offsetSec/3600, (offsetSec%3600)/60)
}
