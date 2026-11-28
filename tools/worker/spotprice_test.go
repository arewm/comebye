package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// priceRunner answers the two price reads from the recorded files (m5.large:
// on-demand $0.096) and refuses everything else, so a dry run that prices a
// spot request runs nothing but reads. spot is the describe-spot-price-history
// answer; spotErr fails that read instead.
func priceRunner(t *testing.T, spot string, spotErr string) *fakeRunner {
	t.Helper()
	od, err := os.ReadFile("testdata/aws/pricing-get-products-m5.large.json")
	if err != nil {
		t.Fatal(err)
	}
	return &fakeRunner{handle: func(c call, _ *fakeRunner) (string, string, error) {
		switch {
		case c.name == "aws" && c.args[1] == "describe-spot-price-history":
			if spotErr != "" {
				return "", spotErr, errors.New(spotErr)
			}
			return spot, "", nil
		case c.name == "aws" && c.args[1] == "get-products":
			return string(od), "", nil
		}
		t.Errorf("not a price read: %s", c.line())
		return "", "", errors.New("refused")
	}}
}

func spotCfg(t *testing.T) *Config {
	c := testAWSCfg(t)
	c.MachineType, c.AWSSpot = "m5.large", true
	return c
}

func TestSpotQuoteZonePriceAndOnDemand(t *testing.T) {
	c := spotCfg(t)
	r := priceRunner(t, `[["m5.large","us-east-1a","0.0400"],["m5.large","us-east-1b","0.0350"]]`, "")
	q := (&awsProv{a: &awsCLI{r: r, cfg: c}, cfg: c}).quoteSpot(context.Background())
	if q.Zone != "us-east-1a" || q.SpotUSDHour != 0.04 || q.SpotUSDDay != 0.96 || q.OnDemandUSDHour != 0.096 || q.Unavailable != "" {
		t.Fatalf("%+v", q)
	}
	want := "spot price now: m5.large in us-east-1a $0.0400/h (on-demand $0.0960/h, 58% less); about $0.96/day for the instance while it runs"
	if got := q.line(); got != want {
		t.Errorf("line:\n got %s\nwant %s", got, want)
	}
}

func TestSpotQuoteFallsBackToTheCheapestZone(t *testing.T) {
	c := spotCfg(t)
	r := priceRunner(t, `[["m5.large","us-east-1c","0.0410"],["m5.large","us-east-1b","0.0350"]]`, "")
	q := (&awsProv{a: &awsCLI{r: r, cfg: c}, cfg: c}).quoteSpot(context.Background())
	if q.Zone != "us-east-1b" || q.SpotUSDHour != 0.035 {
		t.Errorf("%+v", q)
	}
}

func TestSpotQuoteUnavailableSaysSoAndKeepsOnDemand(t *testing.T) {
	c := spotCfg(t)
	r := priceRunner(t, "", "An error occurred (ExpiredToken) when calling the DescribeSpotPriceHistory operation: The security token included in the request is expired")
	q := (&awsProv{a: &awsCLI{r: r, cfg: c}, cfg: c}).quoteSpot(context.Background())
	if q.SpotUSDHour != 0 || !strings.Contains(q.Unavailable, "login expired") {
		t.Fatalf("%+v", q)
	}
	l := q.line()
	if !strings.Contains(l, "price unavailable (the AWS login expired; run aws login)") || !strings.Contains(l, "on-demand is $0.0960/h") || strings.Contains(l, "ExpiredToken") {
		t.Errorf("line: %s", l)
	}
	// no spot price listed at all
	r = priceRunner(t, `[]`, "")
	q = (&awsProv{a: &awsCLI{r: r, cfg: c}, cfg: c}).quoteSpot(context.Background())
	if !strings.Contains(q.line(), "price unavailable (AWS lists no spot price") {
		t.Errorf("line: %s", q.line())
	}
}

// The dry run of a spot request says the price now, reads only prices, and
// with --events also puts the quote on stdout for the provisioner.
func TestDryRunShowsTheSpotPriceNow(t *testing.T) {
	c := spotCfg(t)
	r := priceRunner(t, `[["m5.large","us-east-1a","0.0400"]]`, "")
	e, out, _ := newEnv(t, c, &fakeWorld{}, r)
	e.DryRun = true
	var ev strings.Builder
	e.Events = &eventSink{w: &ev, env: e}
	if err := e.create(context.Background(), "w1", createOpts{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "spot price now: m5.large in us-east-1a $0.0400/h (on-demand $0.0960/h") {
		t.Errorf("plan lacks the price line:\n%s", out.String())
	}
	var got *spotQuote
	for _, l := range strings.Split(strings.TrimSpace(ev.String()), "\n") {
		var m struct {
			V     int        `json:"v"`
			Price *spotQuote `json:"price"`
		}
		if json.Unmarshal([]byte(l), &m) == nil && m.Price != nil {
			got = m.Price
		}
	}
	if got == nil || got.SpotUSDHour != 0.04 || got.OnDemandUSDHour != 0.096 || got.Zone != "us-east-1a" {
		t.Errorf("no price on the events stream: %+v\n%s", got, ev.String())
	}
}

// A failed read is said and does not stop the plan; on-demand and GCE have no line.
func TestDryRunPriceUnavailableDoesNotBlock(t *testing.T) {
	c := spotCfg(t)
	e, out, _ := newEnv(t, c, &fakeWorld{}, priceRunner(t, "", "connection reset by peer"))
	e.DryRun = true
	if err := e.create(context.Background(), "w1", createOpts{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "spot price now: m5.large in us-east-1a: price unavailable (the price lookup failed)") || !strings.Contains(out.String(), "aws ec2 run-instances") {
		t.Errorf("plan:\n%s", out.String())
	}
	c.AWSSpot = false
	e, out, _ = newEnv(t, c, &fakeWorld{}, &fakeRunner{handle: func(cl call, _ *fakeRunner) (string, string, error) {
		t.Errorf("an on-demand dry run ran %s", cl.line())
		return "", "", nil
	}})
	e.DryRun = true
	if err := e.create(context.Background(), "w1", createOpts{}); err != nil || strings.Contains(out.String(), "spot price now") {
		t.Errorf("on-demand: %v\n%s", err, out.String())
	}
}

// A real spot create prints the line before the instance is launched.
func TestCreateShowsTheSpotPriceBeforeLaunch(t *testing.T) {
	w := &fakeWorld{hubVersion: "v0.3.1", peers: map[string]bool{}}
	f := &awsFake{console: consoleKey}
	e, r, c := awsEnv(t, f, w)
	c.AWSSpot = true
	var out strings.Builder
	e.Out = &out
	inner := r.handle
	r.handle = func(cl call, fr *fakeRunner) (string, string, error) {
		if cl.name == "aws" && cl.args[1] == "describe-spot-price-history" {
			return `[["t3.xlarge","us-east-1a","0.0624"]]`, "", nil
		}
		if cl.name == "aws" && cl.args[1] == "get-products" {
			return "", "", errors.New("no pricing here")
		}
		return inner(cl, fr)
	}
	if err := e.create(context.Background(), "w1", createOpts{}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	i, j := strings.Index(s, "spot price now: t3.xlarge in us-east-1a $0.0624/h (on-demand price unavailable)"), strings.Index(s, "4/8 instance")
	if i < 0 || i < j {
		t.Errorf("the price line is missing or before the instance stage (%d, %d):\n%s", i, j, s)
	}
	run := 0
	for k, cl := range r.calls {
		if strings.Contains(cl.line(), "run-instances") {
			run = k
		}
	}
	for k, cl := range r.calls {
		if strings.Contains(cl.line(), "describe-spot-price-history") && k > run {
			t.Errorf("the price was read after the launch")
		}
	}
}
