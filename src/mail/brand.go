package mail

import (
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
)

// logoContentID is the inline image the shared layout shows as cid:cpo-logo.
const logoContentID = "cpo-logo"

// Brand is how a CPO appears on mail to its customers and Drivers.
type Brand struct {
	Name string
	// LogoPNG is a small PNG, empty when the CPO has no logo.
	LogoPNG []byte
}

// Mail priorities, sent lowest first.
const (
	priorityCode         = 1 // someone is waiting on a sign-in screen
	priorityNormal       = 5
	priorityNotification = 7
)

func templatePriority(template string) int {
	switch {
	case strings.HasSuffix(template, "_OTP"):
		return priorityCode
	case template == notificationTemplate:
		return priorityNotification
	default:
		return priorityNormal
	}
}

// isCustomerFacing is true for mail to a CPO's customer or Driver. Mail to
// staff carries their user ID (a support reply can go to either) and always
// comes under our own name.
func isCustomerFacing(job models.MailOutbox) bool {
	if job.CPOID == nil || job.UserID != nil {
		return false
	}
	return strings.HasPrefix(job.Template, "CUSTOMER_") || strings.HasPrefix(job.Template, "DRIVER_")
}
