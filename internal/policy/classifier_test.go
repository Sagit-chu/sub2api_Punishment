package policy

import "testing"

func TestClassifyMatchesExactConfiguredCodes(t *testing.T) {
	code, ok := Classify(Detail{
		UpstreamErrorMessage: "blocked: content_policy_violation",
	}, []string{"content_policy_violation", "auto_suspected_policy_violation"})
	if !ok || code != "content_policy_violation" {
		t.Fatalf("Classify = (%q, %t), want content_policy_violation/true", code, ok)
	}
}

func TestClassifyDoesNotMatchGenericPolicyText(t *testing.T) {
	_, ok := Classify(Detail{
		UpstreamErrorDetail: "policy review required",
	}, []string{"content_policy_violation", "auto_suspected_policy_violation"})
	if ok {
		t.Fatal("expected generic policy text to be ignored")
	}
}

func TestBuildPenaltyKeyPrefersClientRequestID(t *testing.T) {
	key, ok := BuildPenaltyKey("creq-1", 42, "req-1")
	if !ok || key != "creq-1" {
		t.Fatalf("BuildPenaltyKey = (%q, %t), want creq-1/true", key, ok)
	}
}

func TestBuildPenaltyKeyFallsBackToUserAndRequestID(t *testing.T) {
	key, ok := BuildPenaltyKey("", 42, "req-1")
	if !ok || key != "42:req-1" {
		t.Fatalf("BuildPenaltyKey = (%q, %t), want 42:req-1/true", key, ok)
	}
}

func TestBuildPenaltyNoteUsesRequestedMessage(t *testing.T) {
	got := BuildPenaltyNote("content_policy_violation", "creq-1", "req-1", 99)
	want := "Denied by Security Policy: A 10x credit penalty has been incurred for this request."
	if got != want {
		t.Fatalf("BuildPenaltyNote = %q, want %q", got, want)
	}
}
