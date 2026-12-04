
package sitedb

import (
	"nighttroop.t1d.nz/utils/consts"
)


// GetID returns the ID value.
func (m ActivitiesVw) GetID() *string {
	return m.ID
}

// GetName returns the Name value.
func (m ActivitiesVw) GetName() *string {
	return m.Name
}

// GetDeletedAt returns the DeletedAt value.
func (m ActivitiesVw) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m ActivitiesVw) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m ActivitiesVw) GetOccurredAt() *int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m ActivitiesVw) GetCreatedAt() *int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m ActivitiesVw) GetUpdatedAt() *int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m ActivitiesVw) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m ActivitiesVw) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m ActivitiesVw) GetCreatedByIdentityName() *string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m Activity) GetID() string {
	return m.ID
}

// GetName returns the Name value.
func (m Activity) GetName() *string {
	return m.Name
}

// GetDeletedAt returns the DeletedAt value.
func (m Activity) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m Activity) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m Activity) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m Activity) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m Activity) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m Activity) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m Activity) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m Activity) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetIdentityID returns the IdentityID value.
func (m Alarm) GetIdentityID() int64 {
	return m.IdentityID
}

// GetID returns the ID value.
func (m AlarmTransition) GetID() string {
	return m.ID
}

// GetIdentityID returns the IdentityID value.
func (m AlarmTransition) GetIdentityID() int64 {
	return m.IdentityID
}

// GetOccurredAt returns the OccurredAt value.
func (m AlarmTransition) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m AlarmTransition) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetDate returns the Date value.
func (m ColdDay) GetDate() string {
	return m.Date
}

// GetCreatedAt returns the CreatedAt value.
func (m ColdDay) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m ColdDay) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetID returns the ID value.
func (m DeviceReport) GetID() string {
	return m.ID
}

// GetDeletedAt returns the DeletedAt value.
func (m DeviceReport) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m DeviceReport) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m DeviceReport) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m DeviceReport) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m DeviceReport) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m DeviceReport) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m DeviceReport) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m DeviceReport) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m EventGroup) GetID() string {
	return m.ID
}

// GetDeletedAt returns the DeletedAt value.
func (m EventGroup) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m EventGroup) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m EventGroup) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m EventGroup) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m EventGroup) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m EventGroup) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m EventGroup) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m EventGroup) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m FoodIntake) GetID() string {
	return m.ID
}

// GetName returns the Name value.
func (m FoodIntake) GetName() *string {
	return m.Name
}

// GetDeletedAt returns the DeletedAt value.
func (m FoodIntake) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m FoodIntake) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m FoodIntake) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m FoodIntake) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m FoodIntake) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m FoodIntake) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m FoodIntake) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m FoodIntake) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m FoodIntakesVw) GetID() *string {
	return m.ID
}

// GetName returns the Name value.
func (m FoodIntakesVw) GetName() *string {
	return m.Name
}

// GetDeletedAt returns the DeletedAt value.
func (m FoodIntakesVw) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m FoodIntakesVw) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m FoodIntakesVw) GetOccurredAt() *int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m FoodIntakesVw) GetCreatedAt() *int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m FoodIntakesVw) GetUpdatedAt() *int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m FoodIntakesVw) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m FoodIntakesVw) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m FoodIntakesVw) GetCreatedByIdentityName() *string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m FoodPreset) GetID() string {
	return m.ID
}

// GetName returns the Name value.
func (m FoodPreset) GetName() string {
	return m.Name
}

// GetCreatedAt returns the CreatedAt value.
func (m FoodPreset) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m FoodPreset) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m FoodPreset) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m FoodPreset) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m FoodPreset) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetKey returns the Key value.
func (m GeneralSetting) GetKey() string {
	return m.Key
}

// GetType returns the Type value.
func (m GeneralSetting) GetType() string {
	return m.Type
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m GeneralSetting) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetCreatedAt returns the CreatedAt value.
func (m GeneralSetting) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m GeneralSetting) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetID returns the ID value.
func (m GlucoseReading) GetID() string {
	return m.ID
}

// SetReadingType sets the ReadingType value and returns the updated GlucoseReading.
func (m *GlucoseReading) SetReadingType(v string) {
	m.ReadingType = v
}

// GetUnits returns the Units value.
func (m GlucoseReading) GetUnits() *consts.Units {
	return m.Units
}

// GetDelta returns the Delta value.
func (m GlucoseReading) GetDelta() *float64 {
	return m.Delta
}

// GetDeletedAt returns the DeletedAt value.
func (m GlucoseReading) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m GlucoseReading) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m GlucoseReading) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m GlucoseReading) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m GlucoseReading) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m GlucoseReading) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m GlucoseReading) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m GlucoseReading) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m GlucoseReadingsVw) GetID() *string {
	return m.ID
}

// SetReadingType sets the ReadingType value and returns the updated GlucoseReadingsVw.
func (m *GlucoseReadingsVw) SetReadingType(v *string) {
	m.ReadingType = v
}

// GetUnits returns the Units value.
func (m GlucoseReadingsVw) GetUnits() *consts.Units {
	return m.Units
}

// GetDelta returns the Delta value.
func (m GlucoseReadingsVw) GetDelta() *float64 {
	return m.Delta
}

// GetDeletedAt returns the DeletedAt value.
func (m GlucoseReadingsVw) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m GlucoseReadingsVw) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m GlucoseReadingsVw) GetOccurredAt() *int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m GlucoseReadingsVw) GetCreatedAt() *int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m GlucoseReadingsVw) GetUpdatedAt() *int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m GlucoseReadingsVw) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m GlucoseReadingsVw) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m GlucoseReadingsVw) GetCreatedByIdentityName() *string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m InsulinDose) GetID() string {
	return m.ID
}

// GetIcfgJson returns the IcfgJson value.
func (m InsulinDose) GetIcfgJson() *string {
	return m.IcfgJson
}

// GetDeletedAt returns the DeletedAt value.
func (m InsulinDose) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m InsulinDose) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m InsulinDose) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m InsulinDose) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m InsulinDose) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m InsulinDose) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m InsulinDose) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m InsulinDose) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m InsulinDosesVw) GetID() *string {
	return m.ID
}

// GetIcfgJson returns the IcfgJson value.
func (m InsulinDosesVw) GetIcfgJson() *string {
	return m.IcfgJson
}

// GetDeletedAt returns the DeletedAt value.
func (m InsulinDosesVw) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m InsulinDosesVw) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m InsulinDosesVw) GetOccurredAt() *int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m InsulinDosesVw) GetCreatedAt() *int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m InsulinDosesVw) GetUpdatedAt() *int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m InsulinDosesVw) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m InsulinDosesVw) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m InsulinDosesVw) GetCreatedByIdentityName() *string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m LoopSetting) GetID() string {
	return m.ID
}

// GetApp returns the App value.
func (m LoopSetting) GetApp() string {
	return m.App
}

// GetSource returns the Source value.
func (m LoopSetting) GetSource() string {
	return m.Source
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m LoopSetting) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedAt returns the CreatedAt value.
func (m LoopSetting) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetID returns the ID value.
func (m NotificationEvent) GetID() string {
	return m.ID
}

// SetContent sets the Content value and returns the updated NotificationEvent.
func (m *NotificationEvent) SetContent(v *string) {
	m.Content = v
}

// GetDeletedAt returns the DeletedAt value.
func (m NotificationEvent) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m NotificationEvent) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m NotificationEvent) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m NotificationEvent) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m NotificationEvent) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m NotificationEvent) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m NotificationEvent) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m NotificationEvent) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m NotificationEventsVw) GetID() *string {
	return m.ID
}

// SetContent sets the Content value and returns the updated NotificationEventsVw.
func (m *NotificationEventsVw) SetContent(v *string) {
	m.Content = v
}

// GetDeletedAt returns the DeletedAt value.
func (m NotificationEventsVw) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m NotificationEventsVw) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m NotificationEventsVw) GetOccurredAt() *int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m NotificationEventsVw) GetCreatedAt() *int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m NotificationEventsVw) GetUpdatedAt() *int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m NotificationEventsVw) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m NotificationEventsVw) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m NotificationEventsVw) GetCreatedByIdentityName() *string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m ProfilePreset) GetID() string {
	return m.ID
}

// GetName returns the Name value.
func (m ProfilePreset) GetName() string {
	return m.Name
}

// GetDia returns the Dia value.
func (m ProfilePreset) GetDia() *float64 {
	return m.Dia
}

// GetUnits returns the Units value.
func (m ProfilePreset) GetUnits() *consts.Units {
	return m.Units
}

// GetTimezone returns the Timezone value.
func (m ProfilePreset) GetTimezone() *string {
	return m.Timezone
}

// GetCarbRatiosJson returns the CarbRatiosJson value.
func (m ProfilePreset) GetCarbRatiosJson() *string {
	return m.CarbRatiosJson
}

// GetInsulinSensitivitiesJson returns the InsulinSensitivitiesJson value.
func (m ProfilePreset) GetInsulinSensitivitiesJson() *string {
	return m.InsulinSensitivitiesJson
}

// GetBasalRatesJson returns the BasalRatesJson value.
func (m ProfilePreset) GetBasalRatesJson() *string {
	return m.BasalRatesJson
}

// GetTargetsHighJson returns the TargetsHighJson value.
func (m ProfilePreset) GetTargetsHighJson() *string {
	return m.TargetsHighJson
}

// GetTargetsLowJson returns the TargetsLowJson value.
func (m ProfilePreset) GetTargetsLowJson() *string {
	return m.TargetsLowJson
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m ProfilePreset) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m ProfilePreset) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m ProfilePreset) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m ProfilePreset) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m ProfilePreset) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m ProfilePreset) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m ProfilePreset) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m ProfileSwitch) GetID() string {
	return m.ID
}

// GetName returns the Name value.
func (m ProfileSwitch) GetName() string {
	return m.Name
}

// GetIcfgJson returns the IcfgJson value.
func (m ProfileSwitch) GetIcfgJson() *string {
	return m.IcfgJson
}

// GetDia returns the Dia value.
func (m ProfileSwitch) GetDia() *float64 {
	return m.Dia
}

// GetUnits returns the Units value.
func (m ProfileSwitch) GetUnits() *consts.Units {
	return m.Units
}

// GetTimezone returns the Timezone value.
func (m ProfileSwitch) GetTimezone() *string {
	return m.Timezone
}

// GetCarbRatiosJson returns the CarbRatiosJson value.
func (m ProfileSwitch) GetCarbRatiosJson() *string {
	return m.CarbRatiosJson
}

// GetInsulinSensitivitiesJson returns the InsulinSensitivitiesJson value.
func (m ProfileSwitch) GetInsulinSensitivitiesJson() *string {
	return m.InsulinSensitivitiesJson
}

// GetBasalRatesJson returns the BasalRatesJson value.
func (m ProfileSwitch) GetBasalRatesJson() *string {
	return m.BasalRatesJson
}

// GetTargetsHighJson returns the TargetsHighJson value.
func (m ProfileSwitch) GetTargetsHighJson() *string {
	return m.TargetsHighJson
}

// GetTargetsLowJson returns the TargetsLowJson value.
func (m ProfileSwitch) GetTargetsLowJson() *string {
	return m.TargetsLowJson
}

// GetDeletedAt returns the DeletedAt value.
func (m ProfileSwitch) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m ProfileSwitch) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m ProfileSwitch) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m ProfileSwitch) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m ProfileSwitch) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m ProfileSwitch) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m ProfileSwitch) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m ProfileSwitch) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m ProfileSwitchesVw) GetID() *string {
	return m.ID
}

// GetName returns the Name value.
func (m ProfileSwitchesVw) GetName() *string {
	return m.Name
}

// GetIcfgJson returns the IcfgJson value.
func (m ProfileSwitchesVw) GetIcfgJson() *string {
	return m.IcfgJson
}

// GetDia returns the Dia value.
func (m ProfileSwitchesVw) GetDia() *float64 {
	return m.Dia
}

// GetUnits returns the Units value.
func (m ProfileSwitchesVw) GetUnits() *consts.Units {
	return m.Units
}

// GetTimezone returns the Timezone value.
func (m ProfileSwitchesVw) GetTimezone() *string {
	return m.Timezone
}

// GetCarbRatiosJson returns the CarbRatiosJson value.
func (m ProfileSwitchesVw) GetCarbRatiosJson() *string {
	return m.CarbRatiosJson
}

// GetInsulinSensitivitiesJson returns the InsulinSensitivitiesJson value.
func (m ProfileSwitchesVw) GetInsulinSensitivitiesJson() *string {
	return m.InsulinSensitivitiesJson
}

// GetBasalRatesJson returns the BasalRatesJson value.
func (m ProfileSwitchesVw) GetBasalRatesJson() *string {
	return m.BasalRatesJson
}

// GetTargetsHighJson returns the TargetsHighJson value.
func (m ProfileSwitchesVw) GetTargetsHighJson() *string {
	return m.TargetsHighJson
}

// GetTargetsLowJson returns the TargetsLowJson value.
func (m ProfileSwitchesVw) GetTargetsLowJson() *string {
	return m.TargetsLowJson
}

// GetDeletedAt returns the DeletedAt value.
func (m ProfileSwitchesVw) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m ProfileSwitchesVw) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m ProfileSwitchesVw) GetOccurredAt() *int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m ProfileSwitchesVw) GetCreatedAt() *int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m ProfileSwitchesVw) GetUpdatedAt() *int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m ProfileSwitchesVw) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m ProfileSwitchesVw) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m ProfileSwitchesVw) GetCreatedByIdentityName() *string {
	return m.CreatedByIdentityName
}

// GetIdentityID returns the IdentityID value.
func (m Snooze) GetIdentityID() int64 {
	return m.IdentityID
}

// GetID returns the ID value.
func (m SnoozeTransition) GetID() string {
	return m.ID
}

// GetIdentityID returns the IdentityID value.
func (m SnoozeTransition) GetIdentityID() int64 {
	return m.IdentityID
}

// GetOccurredAt returns the OccurredAt value.
func (m SnoozeTransition) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m SnoozeTransition) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetID returns the ID value.
func (m TempBasal) GetID() string {
	return m.ID
}

// GetType returns the Type value.
func (m TempBasal) GetType() *string {
	return m.Type
}

// GetDeletedAt returns the DeletedAt value.
func (m TempBasal) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m TempBasal) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m TempBasal) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m TempBasal) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m TempBasal) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m TempBasal) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m TempBasal) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m TempBasal) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m TempBasalsVw) GetID() *string {
	return m.ID
}

// GetType returns the Type value.
func (m TempBasalsVw) GetType() *string {
	return m.Type
}

// GetDeletedAt returns the DeletedAt value.
func (m TempBasalsVw) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m TempBasalsVw) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m TempBasalsVw) GetOccurredAt() *int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m TempBasalsVw) GetCreatedAt() *int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m TempBasalsVw) GetUpdatedAt() *int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m TempBasalsVw) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m TempBasalsVw) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m TempBasalsVw) GetCreatedByIdentityName() *string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m TempTarget) GetID() string {
	return m.ID
}

// GetHighTargetMgdl returns the HighTargetMgdl value.
func (m TempTarget) GetHighTargetMgdl() float64 {
	return m.HighTargetMgdl
}

// GetLowTargetMgdl returns the LowTargetMgdl value.
func (m TempTarget) GetLowTargetMgdl() float64 {
	return m.LowTargetMgdl
}

// GetDeletedAt returns the DeletedAt value.
func (m TempTarget) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m TempTarget) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m TempTarget) GetOccurredAt() int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m TempTarget) GetCreatedAt() int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m TempTarget) GetUpdatedAt() int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m TempTarget) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m TempTarget) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m TempTarget) GetCreatedByIdentityName() string {
	return m.CreatedByIdentityName
}

// GetID returns the ID value.
func (m TempTargetsVw) GetID() *string {
	return m.ID
}

// GetHighTargetMgdl returns the HighTargetMgdl value.
func (m TempTargetsVw) GetHighTargetMgdl() *float64 {
	return m.HighTargetMgdl
}

// GetLowTargetMgdl returns the LowTargetMgdl value.
func (m TempTargetsVw) GetLowTargetMgdl() *float64 {
	return m.LowTargetMgdl
}

// GetDeletedAt returns the DeletedAt value.
func (m TempTargetsVw) GetDeletedAt() *int64 {
	return m.DeletedAt
}

// GetUtcOffsetMinutes returns the UtcOffsetMinutes value.
func (m TempTargetsVw) GetUtcOffsetMinutes() *int64 {
	return m.UtcOffsetMinutes
}

// GetOccurredAt returns the OccurredAt value.
func (m TempTargetsVw) GetOccurredAt() *int64 {
	return m.OccurredAt
}

// GetCreatedAt returns the CreatedAt value.
func (m TempTargetsVw) GetCreatedAt() *int64 {
	return m.CreatedAt
}

// GetUpdatedAt returns the UpdatedAt value.
func (m TempTargetsVw) GetUpdatedAt() *int64 {
	return m.UpdatedAt
}

// GetCreatedByAppName returns the CreatedByAppName value.
func (m TempTargetsVw) GetCreatedByAppName() *string {
	return m.CreatedByAppName
}

// GetCreatedByDeviceName returns the CreatedByDeviceName value.
func (m TempTargetsVw) GetCreatedByDeviceName() *string {
	return m.CreatedByDeviceName
}

// GetCreatedByIdentityName returns the CreatedByIdentityName value.
func (m TempTargetsVw) GetCreatedByIdentityName() *string {
	return m.CreatedByIdentityName
}

