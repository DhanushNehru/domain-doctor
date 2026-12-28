package health

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/dhanushnehru/domain-doctor/internal/resolver"
)

// DomainHealth contains the results of the health checks
type DomainHealth struct {
	Domain      string
	HasARecord  bool
	HasMXRecord bool
	HasSPF      bool
	HasDMARC    bool
	Issues      []string
	Warnings    []string
}

func SetResolver(dnsServer string) *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{
				Timeout: 5 * time.Second,
			}

			conn, err := d.DialContext(ctx, network, dnsServer)
			if err != nil {
				return nil, fmt.Errorf("dns dial failed: %w", err)
			}

			return conn, nil
		},
	}
}

// Check performs DNS-based health checks on a domain.
// The Host, MX and TXT lookups run concurrently; each collects its own
// issues/warnings and the results are combined in host -> MX -> TXT order
// after all lookups finish, so no goroutine writes to shared slices.
func Check(domain string, r resolver.Resolver) *DomainHealth {
	health := &DomainHealth{
		Domain: domain,
	}

	var wg sync.WaitGroup
	var hostIssues, mxIssues, txtIssues []string
	var txtWarnings []string
	wg.Add(3)

	// Check A/AAAA records (Liveness)
	go func() {
		defer wg.Done()
		ips, err := r.LookupHost(context.Background(), domain)
		if err == nil && len(ips) > 0 {
			health.HasARecord = true
		} else {
			hostIssues = append(hostIssues, "No A or AAAA records found. The domain might not be live.")
		}
	}()

	// Check MX records
	go func() {
		defer wg.Done()
		mxs, err := r.LookupMX(context.Background(), domain)
		if err == nil && hasUsableMX(mxs) {
			health.HasMXRecord = true
		} else if err == nil && len(mxs) > 0 {
			// A null MX record (RFC 7505: a single MX with host ".")
			// is the domain explicitly declaring that it accepts no
			// email, so it must not pass the receiver check.
			mxIssues = append(mxIssues, "Null MX record found. The domain explicitly does not accept email.")
		} else {
			mxIssues = append(mxIssues, "No MX records found. The domain cannot receive email.")
		}
	}()

	// Check TXT records for SPF and DMARC
	go func() {
		defer wg.Done()
		txts, err := r.LookupTXT(context.Background(), domain)
		if err == nil {
			for _, txt := range txts {
				if strings.HasPrefix(txt, "v=spf1") {
					health.HasSPF = true
					if strings.Contains(txt, "+all") {
						txtWarnings = append(txtWarnings, "SPF record uses '+all', which allows anyone to send email on your behalf. Use '~all' or '-all'.")
					}
				}
			}
		} else {
			txtIssues = append(txtIssues, "Could not fetch TXT records for SPF.")
		}

		// Check DMARC (on _dmarc.domain)
		dmarcDomain := "_dmarc." + domain
		dmarcTxts, err := r.LookupTXT(context.Background(), dmarcDomain)
		if err == nil {
			for _, txt := range dmarcTxts {
				if strings.HasPrefix(txt, "v=DMARC1") {
					health.HasDMARC = true
					if dmarcPolicy(txt) == "none" {
						txtWarnings = append(txtWarnings, "DMARC policy is set to 'p=none'. This does not prevent spoofing. Consider upgrading to 'p=quarantine' or 'p=reject'.")
					}
				}
			}
		} else {
			txtWarnings = append(txtWarnings, "No DMARC record found or could not be fetched.")
		}
	}()

	wg.Wait()

	health.Issues = append(health.Issues, hostIssues...)
	health.Issues = append(health.Issues, mxIssues...)
	health.Issues = append(health.Issues, txtIssues...)
	health.Warnings = append(health.Warnings, txtWarnings...)

	if !health.HasSPF {
		health.Issues = append(health.Issues, "No SPF record found. Your emails are highly likely to go to spam.")
	}

	return health
}

// hasUsableMX reports whether any MX record names a real mail host.
// The null MX host "." (RFC 7505) and empty hosts do not count.
func hasUsableMX(mxs []*net.MX) bool {
	for _, mx := range mxs {
		if mx != nil && mx.Host != "" && mx.Host != "." {
			return true
		}
	}
	return false
}

func (h *DomainHealth) RenderReport(showHint bool) string {
	header := lipgloss.JoinVertical(
		lipgloss.Left,
		lipgloss.JoinHorizontal(lipgloss.Left, checkLabel.Render("Domain:"), domainStyle.Render(h.Domain)),
	)

	status := lipgloss.JoinVertical(
		lipgloss.Left,
		renderStatus("Live (A/AAAA)", h.HasARecord),
		renderStatus("Email Receiver (MX)", h.HasMXRecord),
		renderStatus("Sender Policy (SPF)", h.HasSPF),
		renderStatus("Domain Auth (DMARC)", h.HasDMARC),
	)

	passed := 0
	for _, c := range []bool{h.HasARecord, h.HasMXRecord, h.HasSPF, h.HasDMARC} {
		if c {
			passed++
		}
	}

	score := renderScoreBar(passed, 4)

	sections := []string{
		header,
		status,
		dividerStyle.Render(strings.Repeat("─", 50)),
		score,
	}

	if len(h.Warnings) > 0 {
		warnList := []string{warnTitleStyle.Render("⚠  Warnings")}
		for _, w := range h.Warnings {
			row := lipgloss.JoinHorizontal(
				lipgloss.Left,
				warnBullet.Render("."),
				w,
			)
			warnList = append(warnList, row)
		}
		sections = append(sections, lipgloss.JoinVertical(lipgloss.Left, warnList...))
	}

	if len(h.Issues) > 0 {
		issueList := []string{critTitleStyle.Render("✖  Critical Issues")}
		for _, i := range h.Issues {
			row := lipgloss.JoinHorizontal(
				lipgloss.Left,
				critBullet.Render("."),
				i,
			)
			issueList = append(issueList, row)
		}
		sections = append(sections, lipgloss.JoinVertical(lipgloss.Left, issueList...))
	}

	if len(h.Issues) == 0 && len(h.Warnings) == 0 {
		sections = append(
			sections,
			okStyle.Render("✅  All checks passed. Your domain is healthy!"),
		)
	}

	if showHint {
		sections = append(sections,
			hintStyle.Render("Press Enter or Esc to exit"),
		)
	}

	return lipgloss.JoinVertical(
		lipgloss.Left,
		sections...,
	)
}

func renderStatus(name string, passed bool) string {
	var badge string
	if passed {
		badge = passBadge.Render("✓ PASS")
	} else {
		badge = failBadge.Render("✗ FAIL")
	}

	return lipgloss.JoinVertical(
		lipgloss.Left,
		badge,
		checkLabel.Render(name),
	)
}

func renderScoreBar(passed, total int) string {
	filled := scoreBarFill.Render(strings.Repeat("█", passed))
	empty := scoreBarEmpty.Render(strings.Repeat("░", total-passed))

	bar := lipgloss.JoinHorizontal(lipgloss.Left, filled, empty)
	label := scoreBarLabel.Render(fmt.Sprintf(" %d/%d checks passed", passed, total))

	return lipgloss.JoinHorizontal(lipgloss.Left, bar, label)
}

// dmarcPolicy returns the value of the DMARC "p" tag, or "" if there is
// none. Tags are parsed rather than substring-matched so that, for
// example, "sp=none" (the subdomain policy) is not mistaken for the
// domain policy "p=none", and spaces around "=" are accepted.
func dmarcPolicy(record string) string {
	for _, tag := range strings.Split(record, ";") {
		name, value, ok := strings.Cut(tag, "=")
		if ok && strings.TrimSpace(name) == "p" {
			return strings.ToLower(strings.TrimSpace(value))
		}
	}
	return ""
}
