package health

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

func TestRenderStatus_Pass(t *testing.T) {
	out := renderStatus("Live (A/AAAA)", true)
	if !strings.Contains(out, "PASS") {
		t.Errorf("expected PASS in output, got: %q", out)
	}
	if !strings.Contains(out, "Live (A/AAAA)") {
		t.Errorf("expected label in output, got: %q", out)
	}
}

func TestRenderStatus_Fail(t *testing.T) {
	out := renderStatus("Sender Policy (SPF)", false)
	if !strings.Contains(out, "FAIL") {
		t.Errorf("expected FAIL in output, got: %q", out)
	}
	if !strings.Contains(out, "Sender Policy (SPF)") {
		t.Errorf("expected label in output, got: %q", out)
	}
}

func TestRenderScoreBar(t *testing.T) {
	tests := []struct {
		passed, total int
		wantLabel     string
	}{
		{4, 4, "4/4"},
		{0, 4, "0/4"},
		{2, 4, "2/4"},
		{3, 4, "3/4"},
	}

	for _, tt := range tests {
		out := renderScoreBar(tt.passed, tt.total)
		if !strings.Contains(out, tt.wantLabel) {
			t.Errorf("renderScoreBar(%d, %d): expected %q in output, got: %q",
				tt.passed, tt.total, tt.wantLabel, out)
		}
	}
}

func TestRenderReport_AllPassing(t *testing.T) {
	h := &DomainHealth{
		Domain:      "example.com",
		HasARecord:  true,
		HasMXRecord: true,
		HasSPF:      true,
		HasDMARC:    true,
	}
	out := h.RenderReport(false)

	if !strings.Contains(out, "example.com") {
		t.Error("expected domain name in report")
	}
	if !strings.Contains(out, "4/4") {
		t.Error("expected 4/4 score in report")
	}
	if !strings.Contains(out, "All checks passed") {
		t.Error("expected all-clear message in report")
	}
	if strings.Contains(out, "Warnings") {
		t.Error("unexpected Warnings section in all-passing report")
	}
	if strings.Contains(out, "Critical Issues") {
		t.Error("unexpected Critical Issues section in all-passing report")
	}
}

func TestRenderReport_WithIssues(t *testing.T) {
	h := &DomainHealth{
		Domain:  "broken.example",
		Issues:  []string{"No MX records found. The domain cannot receive email."},
	}
	out := h.RenderReport(false)

	if !strings.Contains(out, "Critical Issues") {
		t.Error("expected Critical Issues section")
	}
	if !strings.Contains(out, "No MX records found") {
		t.Error("expected issue message in report")
	}
	if !strings.Contains(out, "0/4") {
		t.Error("expected 0/4 score in report")
	}
	if strings.Contains(out, "All checks passed") {
		t.Error("unexpected all-clear message when issues present")
	}
}

func TestRenderReport_WithWarnings(t *testing.T) {
	h := &DomainHealth{
		Domain:      "warn.example",
		HasARecord:  true,
		HasMXRecord: true,
		HasSPF:      true,
		HasDMARC:    true,
		Warnings:    []string{"DMARC policy is set to 'p=none'."},
	}
	out := h.RenderReport(false)

	if !strings.Contains(out, "Warnings") {
		t.Error("expected Warnings section")
	}
	if !strings.Contains(out, "p=none") {
		t.Error("expected warning message in report")
	}
	if strings.Contains(out, "All checks passed") {
		t.Error("unexpected all-clear message when warnings present")
	}
}

func TestRenderReport_ContainsHint(t *testing.T) {
	h := &DomainHealth{Domain: "example.com"}
	out := h.RenderReport(true)
	if !strings.Contains(out, "Press Enter or Esc to exit") {
		t.Error("expected exit hint in report")
	}
}

type failingResolver struct{}

func (failingResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	return nil, errors.New("no host")
}

func (failingResolver) LookupMX(ctx context.Context, host string) ([]*net.MX, error) {
	return nil, errors.New("no mx")
}

func (failingResolver) LookupTXT(ctx context.Context, host string) ([]string, error) {
	return nil, errors.New("no txt")
}

// All three lookups fail concurrently; run with `go test -race` this
// catches the old direct appends to the shared Issues/Warnings slices.
func TestCheck_ConcurrentFailuresDeterministicOrder(t *testing.T) {
	for i := 0; i < 50; i++ {
		h := Check("broken.example", failingResolver{})
		wantIssues := []string{
			"No A or AAAA records found. The domain might not be live.",
			"No MX records found. The domain cannot receive email.",
			"Could not fetch TXT records for SPF.",
			"No SPF record found. Your emails are highly likely to go to spam.",
		}
		if len(h.Issues) != len(wantIssues) {
			t.Fatalf("iteration %d: got %d issues %q, want %d", i, len(h.Issues), h.Issues, len(wantIssues))
		}
		for j, want := range wantIssues {
			if h.Issues[j] != want {
				t.Errorf("iteration %d: Issues[%d] = %q, want %q", i, j, h.Issues[j], want)
			}
		}
		if len(h.Warnings) != 1 || h.Warnings[0] != "No DMARC record found or could not be fetched." {
			t.Errorf("iteration %d: Warnings = %q", i, h.Warnings)
		}
	}
}

type mxResolver struct{ mxs []*net.MX }

func (mxResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	return []string{"192.0.2.1"}, nil
}
func (r mxResolver) LookupMX(ctx context.Context, host string) ([]*net.MX, error) {
	return r.mxs, nil
}
func (mxResolver) LookupTXT(ctx context.Context, host string) ([]string, error) {
	if strings.HasPrefix(host, "_dmarc.") {
		return []string{"v=DMARC1; p=reject"}, nil
  }
  return []string{"v=spf1 -all"}, nil
}

type dmarcResolver struct{ dmarc string }

func (dmarcResolver) LookupHost(ctx context.Context, host string) ([]string, error) {
	return []string{"192.0.2.1"}, nil
}
func (dmarcResolver) LookupMX(ctx context.Context, host string) ([]*net.MX, error) {
	return []*net.MX{{Host: "mail.example.", Pref: 10}}, nil
}
func (r dmarcResolver) LookupTXT(ctx context.Context, host string) ([]string, error) {
	if strings.HasPrefix(host, "_dmarc.") {
		return []string{r.dmarc}, nil
	}
	return []string{"v=spf1 -all"}, nil
}

func TestCheck_NullMXDoesNotPassReceiverCheck(t *testing.T) {
	// RFC 7505 null MX: the domain explicitly accepts no email, so the
	// Email Receiver check must fail rather than pass on len(mxs) > 0.
	h := Check("example.com", mxResolver{mxs: []*net.MX{{Host: ".", Pref: 0}}})
	if h.HasMXRecord {
		t.Errorf("null MX reported as a usable MX record: %+v", h)
	}
	found := false
	for _, issue := range h.Issues {
		if strings.Contains(issue, "Null MX") {
      found = true
    }
  }
  
    if !found {
      t.Errorf("expected a null MX issue, got %q", h.Issues)
    }
  
    // A real mail host alongside the null host still passes.
    h = Check("example.com", mxResolver{mxs: []*net.MX{{Host: ".", Pref: 0}, {Host: "mail.example.", Pref: 10}}})
    if !h.HasMXRecord {
      t.Errorf("real MX host not recognised: %+v", h)
    }
}

func TestCheck_DMARCSubdomainPolicyIsNotDomainPolicy(t *testing.T) {
	// sp=none must not be read as p=none: the domain policy here is reject.
	h := Check("example.com", dmarcResolver{dmarc: "v=DMARC1; p=reject; sp=none"})
	for _, w := range h.Warnings {
		if strings.Contains(w, "p=none") {
			t.Errorf("unexpected p=none warning for p=reject; sp=none: %q", h.Warnings)
		}
	}
	// Spaces around "=" are allowed in DMARC tags and still mean p=none.
	h = Check("example.com", dmarcResolver{dmarc: "v=DMARC1; p = none"})
	found := false
	for _, w := range h.Warnings {
		if strings.Contains(w, "p=none") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected p=none warning for 'p = none', got %q", h.Warnings)
	}
}
