package projector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"

	"github.com/kumi-blocks/kura/internal/projection/contract"
	"github.com/kumi-blocks/kura/internal/projection/domain"
)

const (
	instrumentationName = "github.com/kumi-blocks/kura/internal/projection/projector"

	ConsumerName = "core-kura-projector"
	LagMetric    = "kura.projection.lag"

	aggregateTransaction = "transaction"
	aggregateHold        = "hold"
	aggregateBalanceKey  = "balance_key"
	aggregateLedger      = "ledger"
	aggregateAsset       = "asset"
	aggregateAccount     = "account"
	aggregateRoute       = "route"
	aggregateFeePackage  = "fee_package"
	aggregateHolder      = "holder"
	aggregateScheduled   = "scheduled_transaction"
	aggregateDailyClose  = "daily_close"

	eventTransactionReversed = "kura.transaction.reversed.v1"
	eventDailyCloseBalances  = "kura.daily_close.balances.v1"
	eventDailyCloseCompleted = "kura.daily_close.completed.v1"
)

// ErrInvalidEvent marks an event whose payload cannot be applied; retrying it never succeeds.
var ErrInvalidEvent = errors.New("invalid event payload")

var Topics = []string{
	"kura.transaction.v1", "kura.hold.v1", "kura.balance_key.v1",
	"kura.ledger.v1", "kura.asset.v1", "kura.account.v1", "kura.route.v1", "kura.fee_package.v1", "kura.holder.v1",
	"kura.scheduled_transaction.v1",
	"kura.daily_close.v1",
}

var tracer = otel.Tracer(instrumentationName)

// Projector applies Kura events to the read model. Every event carries the full state of what it changed,
// so each apply is idempotent and does not depend on the order events arrive in.
type Projector struct {
	store  domain.Projector
	clock  clock.Clock
	logger *slog.Logger
	lag    metric.Float64Gauge
}

func New(store domain.Projector, clk clock.Clock, logger *slog.Logger) (*Projector, error) {
	lag, err := otel.Meter(instrumentationName).Float64Gauge(LagMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time between an event being written and the read model applying it"))
	if err != nil {
		return nil, fmt.Errorf("create projection lag gauge: %w", err)
	}
	return &Projector{store: store, clock: clk, logger: logger, lag: lag}, nil
}

func (p *Projector) HandleEvent(ctx context.Context, event cloudevent.Event) (err error) {
	ctx, span := tracer.Start(ctx, "projector.apply_"+event.AggregateType)
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()

	switch event.AggregateType {
	case aggregateTransaction:
		err = p.applyTransaction(ctx, event)
	case aggregateHold:
		err = p.applyHold(ctx, event)
	case aggregateBalanceKey:
		err = p.applyOverdraftLimit(ctx, event)
	case aggregateLedger:
		err = applySnapshot(ctx, event, contract.ParseLedgerEvent, p.store.SaveLedger)
	case aggregateAsset:
		err = applySnapshot(ctx, event, contract.ParseAssetEvent, p.store.SaveAsset)
	case aggregateAccount:
		err = applySnapshot(ctx, event, contract.ParseAccountEvent, p.store.SaveAccount)
	case aggregateRoute:
		err = applySnapshot(ctx, event, contract.ParseRouteEvent, p.store.SaveRoute)
	case aggregateFeePackage:
		err = applySnapshot(ctx, event, contract.ParseFeePackageEvent, p.store.SaveFeePackage)
	case aggregateHolder:
		err = applySnapshot(ctx, event, contract.ParseHolderEvent, p.store.SaveHolder)
	case aggregateScheduled:
		err = applySnapshot(ctx, event, contract.ParseScheduledTransactionEvent, p.store.SaveScheduledTransaction)
	case aggregateDailyClose:
		err = p.applyDailyClose(ctx, event)
	default:
		p.logger.DebugContext(ctx, "event ignored by the projector", "event_id", event.ID.String(), "event_type", event.Type)
		return nil
	}
	if err != nil {
		return err
	}
	p.recordLag(ctx, event)
	return nil
}

func (p *Projector) applyTransaction(ctx context.Context, event cloudevent.Event) error {
	parsed, err := contract.ParseTransactionEvent(event.Data)
	if err != nil {
		return consumer.MarkPermanent(fmt.Errorf("event %s: %w: %w", event.ID, ErrInvalidEvent, err))
	}
	if err := p.store.SaveTransaction(ctx, parsed.Transaction); err != nil {
		return err
	}
	if event.Type == eventTransactionReversed {
		return nil
	}
	if err := p.store.AddStatementEntries(ctx, parsed.Entries); err != nil {
		return err
	}
	return p.store.ApplyBalanceChanges(ctx, parsed.Changes)
}

func (p *Projector) applyHold(ctx context.Context, event cloudevent.Event) error {
	parsed, err := contract.ParseHoldEvent(event.Data)
	if err != nil {
		return consumer.MarkPermanent(fmt.Errorf("event %s: %w: %w", event.ID, ErrInvalidEvent, err))
	}
	if err := p.store.SaveHold(ctx, parsed.Hold); err != nil {
		return err
	}
	return p.store.ApplyBalanceChanges(ctx, []domain.BalanceChange{parsed.Change})
}

func (p *Projector) applyOverdraftLimit(ctx context.Context, event cloudevent.Event) error {
	limit, err := contract.ParseOverdraftLimitEvent(event.Data, event.AggregateVersion)
	if err != nil {
		return consumer.MarkPermanent(fmt.Errorf("event %s: %w: %w", event.ID, ErrInvalidEvent, err))
	}
	return p.store.SetOverdraftLimit(ctx, limit)
}

// applyDailyClose stores the summary and the balance parts of a close, which may arrive in any order and more
// than once; the store shows the close only when the summary and every part are in.
func (p *Projector) applyDailyClose(ctx context.Context, event cloudevent.Event) error {
	switch event.Type {
	case eventDailyCloseBalances:
		return applySnapshot(ctx, event, contract.ParseDailyCloseBalancesEvent, p.store.SaveDailyCloseBalances)
	case eventDailyCloseCompleted:
		return applySnapshot(ctx, event, contract.ParseDailyCloseCompletedEvent, p.store.SaveDailyClose)
	default:
		p.logger.DebugContext(ctx, "event ignored by the projector", "event_id", event.ID.String(), "event_type", event.Type)
		return nil
	}
}

// applySnapshot stores a resource whose event carries its whole state at the event's version.
func applySnapshot[T any](ctx context.Context, event cloudevent.Event, parse func([]byte) (T, error), save func(context.Context, T) error) error {
	resource, err := parse(event.Data)
	if err != nil {
		return consumer.MarkPermanent(fmt.Errorf("event %s: %w: %w", event.ID, ErrInvalidEvent, err))
	}
	return save(ctx, resource)
}

func (p *Projector) recordLag(ctx context.Context, event cloudevent.Event) {
	if event.Time.IsZero() {
		return
	}
	lag := max(p.clock.Now().Sub(event.Time).Seconds(), 0)
	p.lag.Record(ctx, lag, metric.WithAttributes(attribute.String("aggregate_type", event.AggregateType)))
}
