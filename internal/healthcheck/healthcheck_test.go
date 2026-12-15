package healthcheck

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// noRecords is the resolver's "nothing published" answer.
func noRecords() error {
	return &net.DNSError{Err: "no such host", IsNotFound: true}
}

// alertRecorder collects the warnings the poller raises.
type alertRecorder struct {
	alerts []ListingAlert
}

func (r *alertRecorder) NotifyListing(_ context.Context, alert ListingAlert) {
	r.alerts = append(r.alerts, alert)
}

// TestCheckReportsTheOutboundAddress covers one round end to end with the
// lookups injected: the address, its reverse entry, and the blocklists.
func TestCheckReportsTheOutboundAddress(t *testing.T) {
	checker := &Checker{
		PublicIP: func(context.Context) (string, error) { return "203.0.113.7", nil },
		LookupPTR: func(_ context.Context, ip string) ([]string, error) {
			if ip == "203.0.113.7" {
				return []string{"mail.example.com."}, nil
			}
			return nil, noRecords()
		},
		LookupIP: func(_ context.Context, host string) ([]string, error) {
			switch host {
			case "mail.example.com":
				// The PTR resolves back: the reverse entry is consistent.
				return []string{"203.0.113.7"}, nil
			case "7.113.0.203.bl.spamcop.net":
				return []string{"127.0.0.2"}, nil
			default:
				return nil, noRecords()
			}
		},
		LookupTXT: func(_ context.Context, host string) ([]string, error) {
			if host == "7.113.0.203.bl.spamcop.net" {
				return []string{"https://bl.spamcop.net/listing/12345"}, nil
			}
			return nil, noRecords()
		},
		Zones:        []string{"bl.spamcop.net", "bl.blocklist.de"},
		QueryTimeout: 2 * time.Second,
	}

	report, err := checker.Check(context.Background(), "mail.example.com")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if report.IP != "203.0.113.7" || report.IPSource != "checkip.dyndns.org" {
		t.Errorf("ip = %q (%q), want 203.0.113.7 from checkip.dyndns.org", report.IP, report.IPSource)
	}
	if !report.Reverse.Consistent || !report.Reverse.MatchesHostname {
		t.Errorf("reverse = %+v, want consistent and hostname-matched", report.Reverse)
	}
	if report.DNSBL.Checked != 2 || report.DNSBL.Listed != 1 {
		t.Fatalf("dnsbl = %+v, want 2 checked and 1 listed", report.DNSBL)
	}
	var listed, clean DNSBLResult
	for _, res := range report.DNSBL.Results {
		if res.Zone == "bl.spamcop.net" {
			listed = res
		} else {
			clean = res
		}
	}
	if !listed.Listed || listed.Code != 2 || len(listed.Reasons) != 1 {
		t.Errorf("listed result = %+v, want code 2 with the published reason", listed)
	}
	if clean.Listed || clean.Error != "" {
		t.Errorf("clean result = %+v, want not listed and no error", clean)
	}
}

// TestCheckUsesTheConfiguredRelayAddress covers the deployment that sends
// through a relay: the checks belong on the address receiving servers see, not
// on the host's own egress, and the public-IP service is not asked at all.
func TestCheckUsesTheConfiguredRelayAddress(t *testing.T) {
	publicAsked := false
	checker := &Checker{
		RelayOutboundIP: "198.51.100.9",
		PublicIP: func(context.Context) (string, error) {
			publicAsked = true
			return "203.0.113.7", nil
		},
		LookupPTR: func(context.Context, string) ([]string, error) { return nil, noRecords() },
		LookupIP:  func(context.Context, string) ([]string, error) { return nil, noRecords() },
		Zones:     []string{"bl.example.zone"},
	}

	report, err := checker.Check(context.Background(), "mail.example.com")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if publicAsked {
		t.Error("the public IP service was asked although a relay address is configured")
	}
	if report.IP != "198.51.100.9" || report.IPSource != "configured relay address" {
		t.Errorf("ip = %q (%q), want the configured relay address", report.IP, report.IPSource)
	}
}

// TestCheckResolvesARelayHostname covers a relay configured by name: the
// address is resolved when the round runs.
func TestCheckResolvesARelayHostname(t *testing.T) {
	checker := &Checker{
		RelayOutboundIP: "relay.example.net",
		LookupIP: func(_ context.Context, host string) ([]string, error) {
			if host == "relay.example.net" {
				return []string{"198.51.100.20"}, nil
			}
			return nil, noRecords()
		},
		LookupPTR: func(context.Context, string) ([]string, error) { return nil, noRecords() },
		Zones:     []string{},
	}
	report, err := checker.Check(context.Background(), "mail.example.com")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if report.IP != "198.51.100.20" {
		t.Errorf("ip = %q, want the resolved relay address", report.IP)
	}
}

// TestTimeoutIsNotAListing is the rule the Health page depends on: a blocklist
// that does not answer in time is a timeout, and a timeout is never a listing.
func TestTimeoutIsNotAListing(t *testing.T) {
	checker := &Checker{
		PublicIP:  func(context.Context) (string, error) { return "203.0.113.7", nil },
		LookupPTR: func(context.Context, string) ([]string, error) { return nil, noRecords() },
		LookupIP: func(ctx context.Context, host string) ([]string, error) {
			if strings.HasSuffix(host, ".slow.zone") {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return nil, noRecords()
		},
		Zones:        []string{"slow.zone", "clean.zone"},
		QueryTimeout: 50 * time.Millisecond,
	}

	report, err := checker.Check(context.Background(), "mail.example.com")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if report.DNSBL.Listed != 0 {
		t.Errorf("listed = %d, want 0: a timeout is not a listing", report.DNSBL.Listed)
	}
	var slow DNSBLResult
	for _, res := range report.DNSBL.Results {
		if res.Zone == "slow.zone" {
			slow = res
		}
	}
	if slow.Listed || slow.Error != "timeout" {
		t.Errorf("slow result = %+v, want a timeout error and no listing", slow)
	}
}

// TestPollerWarnsOnlyOnCleanToListedTransitions is the warning rule: a cold
// start has no previous state, a listing that stays does not send again, and
// only clean-then-listed between two published rounds is a transition.
func TestPollerWarnsOnlyOnCleanToListedTransitions(t *testing.T) {
	listed := map[string]bool{"bl.example.zone": false}
	recorder := &alertRecorder{}
	checker := &Checker{
		PublicIP:  func(context.Context) (string, error) { return "203.0.113.7", nil },
		LookupPTR: func(context.Context, string) ([]string, error) { return nil, noRecords() },
		LookupIP: func(_ context.Context, host string) ([]string, error) {
			zone := strings.TrimPrefix(host, "7.113.0.203.")
			if listed[zone] {
				return []string{"127.0.0.2"}, nil
			}
			return nil, noRecords()
		},
		Zones:        []string{"bl.example.zone"},
		QueryTimeout: 2 * time.Second,
	}
	poller := NewPoller(checker, time.Hour, "mail.example.com", recorder)
	ctx := context.Background()

	// Round 1, cold start: clean, and nothing to warn about in any case.
	poller.RunOnce(ctx)
	if len(recorder.alerts) != 0 {
		t.Fatalf("the cold start warned: %+v", recorder.alerts)
	}

	// Round 2: the blocklist moves from clean to listed — the one transition
	// that warns, naming the zone, the code and the address.
	listed["bl.example.zone"] = true
	poller.RunOnce(ctx)
	if len(recorder.alerts) != 1 {
		t.Fatalf("the transition did not warn: %+v", recorder.alerts)
	}
	alert := recorder.alerts[0]
	if alert.IP != "203.0.113.7" || len(alert.Zones) != 1 || alert.Zones[0].Zone != "bl.example.zone" || alert.Zones[0].Code != 2 {
		t.Errorf("alert = %+v, want the listed zone with its code", alert)
	}

	// Round 3: still listed — a repeat is not a transition.
	poller.RunOnce(ctx)
	if len(recorder.alerts) != 1 {
		t.Errorf("a continued listing warned again: %+v", recorder.alerts)
	}

	// Round 4: clean again and listed again — a new transition warns again.
	listed["bl.example.zone"] = false
	poller.RunOnce(ctx)
	listed["bl.example.zone"] = true
	poller.RunOnce(ctx)
	if len(recorder.alerts) != 2 {
		t.Errorf("the second transition did not warn: %+v", recorder.alerts)
	}
}

// TestPollerDoesNotWarnWhenThePreviousStateIsUnknown covers the two unknown
// cases: a zone that timed out in the previous round, and a round that failed
// altogether. Neither is a clean-then-listed transition, and neither warns.
func TestPollerDoesNotWarnWhenThePreviousStateIsUnknown(t *testing.T) {
	timingOut := true
	recorder := &alertRecorder{}
	checker := &Checker{
		PublicIP:  func(context.Context) (string, error) { return "203.0.113.7", nil },
		LookupPTR: func(context.Context, string) ([]string, error) { return nil, noRecords() },
		LookupIP: func(ctx context.Context, host string) ([]string, error) {
			if timingOut && strings.HasSuffix(host, ".slow.zone") {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			if strings.HasSuffix(host, ".bl.example.zone") {
				return []string{"127.0.0.2"}, nil
			}
			return nil, noRecords()
		},
		Zones:        []string{"slow.zone", "bl.example.zone"},
		QueryTimeout: 50 * time.Millisecond,
	}
	poller := NewPoller(checker, time.Hour, "mail.example.com", recorder)
	ctx := context.Background()

	// Round 1: slow.zone times out, bl.example.zone is clean.
	poller.RunOnce(ctx)
	if len(recorder.alerts) != 0 {
		t.Fatalf("the first round warned: %+v", recorder.alerts)
	}

	// Round 2: slow.zone answers listed. Its previous state was a timeout —
	// unknown, not clean — so nothing is sent.
	timingOut = false
	poller.RunOnce(ctx)
	if len(recorder.alerts) != 0 {
		t.Errorf("a listing after an unknown state warned: %+v", recorder.alerts)
	}

	// A failed round keeps the previous report and says why.
	poller.checker.PublicIP = func(context.Context) (string, error) {
		return "", errors.New("the public IP service is down")
	}
	poller.RunOnce(ctx)
	status := poller.Status()
	if !status.Ready || status.Report == nil || status.Report.IP != "203.0.113.7" {
		t.Errorf("status after a failed round = %+v, want the previous report kept", status)
	}
	if status.LastError == "" {
		t.Error("status.LastError is empty after a failed round")
	}
	if len(recorder.alerts) != 0 {
		t.Errorf("a failed round warned: %+v", recorder.alerts)
	}
}

// TestPollerStatusBeforeTheFirstRound covers the window a server starts in:
// no completed round yet, so the endpoint has nothing to serve.
func TestPollerStatusBeforeTheFirstRound(t *testing.T) {
	checker := &Checker{
		PublicIP:  func(context.Context) (string, error) { return "203.0.113.7", nil },
		LookupPTR: func(context.Context, string) ([]string, error) { return nil, noRecords() },
		LookupIP:  func(context.Context, string) ([]string, error) { return nil, noRecords() },
		Zones:     []string{},
	}
	poller := NewPoller(checker, 0, "mail.example.com", nil)
	if status := poller.Status(); status.Ready || status.Report != nil {
		t.Errorf("status before the first round = %+v, want not ready", status)
	}
	if poller.interval != defaultInterval {
		t.Errorf("interval = %s, want the default for a zero configuration", poller.interval)
	}
}
