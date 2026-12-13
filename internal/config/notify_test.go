package config

import "testing"

func TestNotifyPolicies(t *testing.T) {
	for _, v := range []string{"", "slack:failures, discord:all, generic:off", "script:off"} {
		if err := ValidatePolicies(v); err != nil {
			t.Fatal(v, err)
		}
	}
	for _, v := range []string{"slack", "slack:off,", "slack:off,slack:all", "unknown:failures", "script:bogus"} {
		if err := ValidatePolicies(v); err == nil {
			t.Fatal("accepted", v)
		}
	}
}

func TestRejectInvalidNotificationConfig(t *testing.T) {
	o := defaults()
	o["NOTIFY_POLICIES"] = "unknown:failures"
	if err := o.validateSettings(); err == nil {
		t.Fatal("accepted invalid channel")
	}
}
