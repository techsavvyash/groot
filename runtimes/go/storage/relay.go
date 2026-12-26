package storage

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

var (
	// ErrInvalidEvent marks an undeliverable envelope.
	ErrInvalidEvent = errors.New("event is invalid")
	// ErrUncertainEffect marks an external effect that must be reconciled
	// before another delivery attempt.
	ErrUncertainEffect = errors.New("external delivery outcome is uncertain")
)

type Queue interface {
	Claim(context.Context, int, time.Duration) ([]Lease, error)
	Acknowledge(context.Context, Lease) error
	Fail(context.Context, Lease, Failure) error
}

// Publisher returns nil only after a durable downstream acknowledgement.
// It should honor cancellation and return promptly. Relay records a deadline
// before waiting for publisher cleanup, but cannot stop arbitrary external I/O.
type Publisher interface {
	Publish(context.Context, Event) error
}
type PublishFunc func(context.Context, Event) error

func (f PublishFunc) Publish(ctx context.Context, event Event) error { return f(ctx, event) }

type RetryPolicy struct {
	Base, Max   time.Duration
	MaxAttempts int
	// Jitter returns a non-negative offset no greater than the given window.
	// When omitted, jitter is random.
	Jitter func(time.Duration) time.Duration
}

func (p RetryPolicy) validate() error {
	if p.Base <= 0 || p.Max < p.Base || p.MaxAttempts <= 0 {
		return errors.New("relay retry policy requires positive attempts and ordered delays")
	}
	return nil
}

func (p RetryPolicy) delay(attempt int) time.Duration {
	cap := p.Base
	for step := 1; step < attempt && cap < p.Max; step++ {
		if cap > p.Max/2 {
			cap = p.Max
			break
		}
		cap *= 2
	}
	window := cap / 2
	if window == 0 {
		return cap
	}
	if p.Jitter != nil {
		return cap - window + min(window, max(0, p.Jitter(window)))
	}
	return cap - window + time.Duration(rand.Int64N(int64(window)+1))
}

// Relay acquires a bounded batch, releases the claim transaction and publishes
// outside that transaction. Acknowledgement remains fenced by each lease.
// Loss of the worker before a durable transition still permits reclaim, so
// downstream delivery must tolerate at-least-once execution.
type Relay struct {
	Queue         Queue
	Publisher     Publisher
	BatchSize     int
	LeaseDuration time.Duration
	Retry         RetryPolicy
}

type RelayReport struct{ Claimed, Published, Retrying, Quarantined, LeaseLost int }

func (r Relay) RunOnce(ctx context.Context) (RelayReport, error) {
	var report RelayReport
	if r.Queue == nil || r.Publisher == nil || r.BatchSize <= 0 || r.LeaseDuration < time.Microsecond {
		return report, errors.New("relay requires a queue, publisher, positive batch and lease duration")
	}
	if err := r.Retry.validate(); err != nil {
		return report, err
	}
	claimStarted := time.Now()
	leases, err := r.Queue.Claim(ctx, r.BatchSize, r.LeaseDuration)
	if err != nil {
		return report, err
	}
	report.Claimed = len(leases)
	for _, lease := range leases {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		// Leave part of the local lease budget to persist the outcome.
		// The database owns the fence; local monotonic time is conservative.
		leaseDeadline := claimStarted.Add(r.LeaseDuration)
		publishDeadline := leaseDeadline.Add(-min(r.LeaseDuration/4, time.Second))
		if !publishDeadline.After(time.Now()) {
			report.LeaseLost++
			continue
		}
		failure, err := r.deliver(ctx, lease, publishDeadline, leaseDeadline)
		if err == nil {
			switch {
			case failure.Code == "":
				report.Published++
			case failure.Quarantine:
				report.Quarantined++
			default:
				report.Retrying++
			}
		}
		if errors.Is(err, ErrLeaseLost) {
			report.LeaseLost++
			continue
		}
		if err != nil {
			return report, err
		}
	}
	return report, nil
}

func (r Relay) deliver(ctx context.Context, lease Lease, publishDeadline, leaseDeadline time.Time) (Failure, error) {
	attempt, cancel := context.WithDeadline(ctx, publishDeadline)
	defer cancel()
	transition, finish := context.WithDeadline(ctx, leaseDeadline)
	defer finish()

	uncertain := Failure{Code: "delivery.uncertain", Quarantine: true}
	timedOut := make(chan error, 1)
	stop := context.AfterFunc(attempt, func() {
		if err := ctx.Err(); err != nil {
			timedOut <- err
			return
		}
		timedOut <- r.Queue.Fail(transition, lease, uncertain)
	})
	defer stop()

	published := r.Publisher.Publish(attempt, lease.Event)
	if !stop() {
		// The deadline handler owns the durable transition. It can record
		// uncertainty even when the publisher has lengthy cancellation cleanup.
		return uncertain, <-timedOut
	}
	if err := ctx.Err(); err != nil {
		return Failure{}, err
	}
	if errors.Is(attempt.Err(), context.DeadlineExceeded) {
		return uncertain, r.Queue.Fail(transition, lease, uncertain)
	}
	if published == nil {
		return Failure{}, r.Queue.Acknowledge(transition, lease)
	}
	failure := r.classify(lease, published)
	return failure, r.Queue.Fail(transition, lease, failure)
}

func (r Relay) classify(lease Lease, err error) Failure {
	switch {
	case errors.Is(err, ErrInvalidEvent):
		return Failure{Code: "delivery.invalid", Quarantine: true}
	case errors.Is(err, ErrUncertainEffect), errors.Is(err, context.DeadlineExceeded):
		return Failure{Code: "delivery.uncertain", Quarantine: true}
	case lease.Attempts >= r.Retry.MaxAttempts:
		return Failure{Code: "delivery.exhausted", Quarantine: true}
	default:
		return Failure{Code: "delivery.retry", Delay: r.Retry.delay(lease.Attempts)}
	}
}
