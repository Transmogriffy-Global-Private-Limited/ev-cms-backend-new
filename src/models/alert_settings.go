package models

import (
	"time"

	"github.com/google/uuid"
)

// CPOAlertSettings holds a CPO's limits for the office alerts it may change
// (migration 000117). Defaults and ranges are in src/cpoanalytics.
type CPOAlertSettings struct {
	CPOID                         uuid.UUID `gorm:"type:uuid;primaryKey"`
	ChargerSwitchingEnabled       bool
	ChargerSwitchingCount         int
	ChargerSwitchingWithinMinutes int
	ChargerOfflineEnabled         bool
	ChargerOfflineAfterMinutes    int
	ConnectorFaultEnabled         bool
	ConnectorFaultAfterMinutes    int
	FailedStartsEnabled           bool
	FailedStartsCount             int
	FailedStartsWithinHours       int
	DisputeWaitingEnabled         bool
	DisputeWaitingAfterHours      int
	CreatedAt                     time.Time
	UpdatedAt                     time.Time
}

func (CPOAlertSettings) TableName() string { return "cpo_alert_settings" }
