package sitedb

// goverter:converter
// goverter:output:format function
// goverter:enum:unknown @ignore
// goverter:output:file ./z_converter.go
type ToCreateParams interface {
	// EVENT GROUP EVENTS: each event its row joins, through the event's view, whose every column can be NULL, as the
	// event's own row. Copied field by field, rather than through JSON, as every treatment read makes them.
	// goverter:useZeroValueOnPointerInconsistency
	GlucoseReadingFromView(source GlucoseReadingsVw) GlucoseReading
	// goverter:useZeroValueOnPointerInconsistency
	InsulinDoseFromView(source InsulinDosesVw) InsulinDose
	// goverter:useZeroValueOnPointerInconsistency
	FoodIntakeFromView(source FoodIntakesVw) FoodIntake
	// goverter:useZeroValueOnPointerInconsistency
	TempBasalFromView(source TempBasalsVw) TempBasal
	// goverter:useZeroValueOnPointerInconsistency
	TempTargetFromView(source TempTargetsVw) TempTarget
	// goverter:useZeroValueOnPointerInconsistency
	ProfileSwitchFromView(source ProfileSwitchesVw) ProfileSwitch
	// goverter:useZeroValueOnPointerInconsistency
	ActivityFromView(source ActivitiesVw) Activity
	// goverter:useZeroValueOnPointerInconsistency
	NotificationEventFromView(source NotificationEventsVw) NotificationEvent

	// ENTRIES: a Nightscout search's rows, with only the columns its documents write, as readings that share their
	// values
	// goverter:skipCopySameType
	// goverter:ignoreMissing
	EntryFromSearch(source SearchEntriesRow) GlucoseReading
	// goverter:skipCopySameType
	// goverter:ignoreMissing
	EntryFromAll(source AllEntriesRow) GlucoseReading
}
