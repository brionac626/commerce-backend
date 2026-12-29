package order

import "fmt"

const (
	StatusPendingPayment = "PENDING_PAYMENT"
	StatusPaid           = "PAID"
	StatusShipped        = "SHIPPED"
	StatusCompleted      = "COMPLETED"
	StatusCancelled      = "CANCELLED"
	StatusRefunding      = "REFUNDING"
	StatusRefunded       = "REFUNDED"
)

var allowedTransitions = map[string]map[string]bool{
	StatusPendingPayment: {
		StatusPaid:      true,
		StatusCancelled: true,
	},
	StatusPaid: {
		StatusShipped:   true,
		StatusRefunding: true,
	},
	StatusShipped: {
		StatusCompleted: true,
		StatusRefunding: true,
	},
	StatusRefunding: {
		StatusRefunded: true,
	},
}

// CanTransition reports whether an order may legally transition from one status to another.
func CanTransition(from, to string) bool {
	targets, ok := allowedTransitions[from]
	if !ok {
		return false
	}
	return targets[to]
}

// ValidateTransition checks order state transition validity and returns a descriptive error if forbidden.
func ValidateTransition(from, to string) error {
	if !CanTransition(from, to) {
		return fmt.Errorf("invalid order state transition: %s -> %s", from, to)
	}
	return nil
}

// IsValidStatus reports whether s is a known OpenAPI OrderStatus enum value.
func IsValidStatus(s string) bool {
	switch s {
	case StatusPendingPayment, StatusPaid, StatusShipped, StatusCompleted, StatusCancelled, StatusRefunding, StatusRefunded:
		return true
	default:
		return false
	}
}
