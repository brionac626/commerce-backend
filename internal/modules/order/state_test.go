package order

import "testing"

func TestOrderStateMachine(t *testing.T) {
	validCases := [][2]string{
		{StatusPendingPayment, StatusPaid},
		{StatusPendingPayment, StatusCancelled},
		{StatusPaid, StatusShipped},
		{StatusPaid, StatusRefunding},
		{StatusShipped, StatusCompleted},
		{StatusShipped, StatusRefunding},
		{StatusRefunding, StatusRefunded},
	}
	for _, tc := range validCases {
		if err := ValidateTransition(tc[0], tc[1]); err != nil {
			t.Errorf("expected transition %s -> %s to be valid, got error: %v", tc[0], tc[1], err)
		}
	}

	invalidCases := [][2]string{
		{StatusPendingPayment, StatusShipped},
		{StatusPendingPayment, StatusRefunded},
		{StatusCancelled, StatusPaid},
		{StatusCompleted, StatusCancelled},
		{StatusRefunded, StatusPaid},
		{StatusPaid, StatusCancelled},
		{StatusShipped, StatusPaid},
		{StatusRefunding, StatusShipped},
	}
	for _, tc := range invalidCases {
		if err := ValidateTransition(tc[0], tc[1]); err == nil {
			t.Errorf("expected transition %s -> %s to be invalid, got nil", tc[0], tc[1])
		}
	}
}
