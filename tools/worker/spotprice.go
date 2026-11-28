package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

// spotQuote is what an AWS spot host costs at the moment it is asked for: the
// zone's spot price now, read live with describe-spot-price-history (the same
// read the launch-price tag uses, never the catalog's cache), next to the
// on-demand price of the same type. Both are the instance alone, per hour; the
// public IPv4 and the disks are extra. Unavailable says why the spot price
// could not be read: nothing waits on it, and the launch goes ahead.
type spotQuote struct {
	Type            string  `json:"type"`
	Region          string  `json:"region"`
	Zone            string  `json:"zone,omitempty"`
	SpotUSDHour     float64 `json:"spot_usd_hour,omitempty"`
	SpotUSDDay      float64 `json:"spot_usd_day,omitempty"`
	OnDemandUSDHour float64 `json:"on_demand_usd_hour,omitempty"`
	Unavailable     string  `json:"unavailable,omitempty"`
}

// quoteTimeout bounds the two reads: a slow price never holds a launch up for long.
const quoteTimeout = 20 * time.Second

// spotPriceNow is the current spot price of the config's type in its zone,
// else in the cheapest zone that has one (and that zone).
func (p *awsProv) spotPriceNow(ctx context.Context) (float64, string, error) {
	c := p.cfg
	raw, err := fetchSpotPrices(ctx, p.a, time.Now(), []string{c.MachineType})
	if err != nil {
		return 0, "", err
	}
	var m map[string]map[string]float64
	if json.Unmarshal(raw, &m) != nil || len(m[c.MachineType]) == 0 {
		return 0, "", errNoSpotPrice
	}
	if v, ok := m[c.MachineType][c.AWSAZ]; ok && v > 0 {
		return v, c.AWSAZ, nil
	}
	lo, zone := 0.0, ""
	for z, v := range m[c.MachineType] {
		if v > 0 && (lo == 0 || v < lo || (v == lo && z < zone)) {
			lo, zone = v, z
		}
	}
	if lo == 0 {
		return 0, "", errNoSpotPrice
	}
	return lo, zone, nil
}

var errNoSpotPrice = errors.New("AWS has no spot price for this type here")

// onDemandNow is the on-demand list price of the config's type (Pricing API).
func (p *awsProv) onDemandNow(ctx context.Context) (float64, bool) {
	raw, err := fetchOnDemand(ctx, p.a, p.cfg.AWSRegion, []string{p.cfg.MachineType})
	if err != nil {
		return 0, false
	}
	var m map[string]float64
	if json.Unmarshal(raw, &m) != nil {
		return 0, false
	}
	v, ok := m[p.cfg.MachineType]
	return v, ok && v > 0
}

// quoteSpot reads the spot price, then the on-demand one, within quoteTimeout.
func (p *awsProv) quoteSpot(ctx context.Context) spotQuote {
	ctx, cancel := context.WithTimeout(ctx, quoteTimeout)
	defer cancel()
	q := spotQuote{Type: p.cfg.MachineType, Region: p.cfg.AWSRegion, Zone: p.cfg.AWSAZ}
	if spot, zone, err := p.spotPriceNow(ctx); err != nil {
		q.Unavailable = priceWhy(err)
	} else {
		q.Zone, q.SpotUSDHour, q.SpotUSDDay = zone, round4(spot), round2(spot*24)
	}
	if od, ok := p.onDemandNow(ctx); ok {
		q.OnDemandUSDHour = round4(od)
	}
	return q
}

// priceWhy is a short reason the price is unavailable, never the cloud's raw text.
func priceWhy(err error) string {
	switch {
	case errors.Is(err, errNoSpotPrice):
		return "AWS lists no spot price for this type in the region"
	case errors.Is(err, context.DeadlineExceeded):
		return "the price lookup timed out"
	case classify(err, "") == classCredsExpired:
		return "the AWS login expired; run aws login"
	}
	return "the price lookup failed"
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// line is the one line a person reads, before the launch or in the plan.
func (q spotQuote) line() string {
	where := q.Type
	if q.Zone != "" {
		where += " in " + q.Zone
	}
	if q.Unavailable != "" {
		od := ""
		if q.OnDemandUSDHour > 0 {
			od = fmt.Sprintf("; on-demand is $%.4f/h", q.OnDemandUSDHour)
		}
		return fmt.Sprintf("spot price now: %s: price unavailable (%s)%s", where, q.Unavailable, od)
	}
	od := "on-demand price unavailable"
	if q.OnDemandUSDHour > 0 {
		od = fmt.Sprintf("on-demand $%.4f/h", q.OnDemandUSDHour)
		if q.SpotUSDHour < q.OnDemandUSDHour {
			od += fmt.Sprintf(", %d%% less", int((1-q.SpotUSDHour/q.OnDemandUSDHour)*100+0.5))
		}
	}
	return fmt.Sprintf("spot price now: %s $%.4f/h (%s); about $%.2f/day for the instance while it runs", where, q.SpotUSDHour, od, q.SpotUSDDay)
}

// spotQuoter is a provider that prices a spot launch live (AWS only).
type spotQuoter interface {
	quoteSpot(ctx context.Context) spotQuote
}

// showSpotPrice prints the quote's line and, with --events, puts it on stdout
// as {"v":1,"price":{...}} for the provisioner. Only an AWS spot request has one.
func (e *env) showSpotPrice(ctx context.Context) {
	if e.Cfg.Provider != "aws" || !e.Cfg.AWSSpot {
		return
	}
	pq, ok := e.prov().(spotQuoter)
	if !ok {
		return
	}
	q := pq.quoteSpot(ctx)
	e.printf("%s\n", e.sanitize(q.line()))
	if e.Events != nil {
		e.Events.price(q)
	}
}

func (s *eventSink) price(q spotQuote) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q.Unavailable = s.env.sanitize(q.Unavailable)
	b, _ := json.Marshal(map[string]any{"v": eventsVersion, "price": q})
	s.w.Write(append(b, '\n'))
}
