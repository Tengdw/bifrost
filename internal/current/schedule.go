package current

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"bifrost/internal/applog"

	"github.com/jackc/pgx/v5"
)

const collectionInterval = 15 * time.Minute
const scheduleLockID = 1578283632

var errSlotPending = errors.New("wallet from previous slot still running")

var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)

func dayStart(at time.Time) time.Time {
	local := at.In(beijing)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, beijing)
}

// StartScheduler 用独立连接持有单实例锁，旧进程退出时由数据库释放。
func (s *Service) StartScheduler(ctx context.Context, enabled bool) error {
	return s.StartSchedulerWithCheck(ctx, enabled, nil)
}

// StartSchedulerWithCheck holds the workspace lock through the startup check
// and only starts collection after the check succeeds.
func (s *Service) StartSchedulerWithCheck(ctx context.Context, enabled bool, check func(context.Context) error) error {
	conn, err := s.acquireSchedulerLock(ctx)
	if err != nil {
		return err
	}
	if check != nil {
		if err := check(ctx); err != nil {
			_ = conn.Close(context.Background())
			return err
		}
	}
	if s.requestGate != nil {
		if err := s.requestGate.Restore(ctx); err != nil {
			slog.ErrorContext(ctx, "restore exchange bans failed", "reason", applog.FailureReason(err))
			_ = conn.Close(ctx)
			return fmt.Errorf("cannot restore holdings exchange bans; verify database migrations")
		}
	}
	if err := s.Recover(ctx); err != nil {
		_ = conn.Close(ctx)
		return err
	}
	if !enabled {
		go func() {
			<-s.ctx.Done()
			_ = conn.Close(context.Background())
		}()
		return nil
	}
	go s.runScheduler(conn)
	return nil
}

func (s *Service) acquireSchedulerLock(ctx context.Context) (*pgx.Conn, error) {
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
	if err != nil {
		slog.ErrorContext(ctx, "open scheduler connection failed", "reason", applog.FailureReason(err))
		return nil, fmt.Errorf("cannot establish scheduler connection")
	}
	var acquired bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", scheduleLockID).Scan(&acquired); err != nil || !acquired {
		reason := "lock_held"
		if err != nil {
			reason = applog.FailureReason(err)
		}
		slog.ErrorContext(ctx, "acquire scheduler lock failed", "reason", reason)
		_ = conn.Close(ctx)
		return nil, fmt.Errorf("cannot acquire workspace collector lock; check for another running instance")
	}
	return conn, nil
}

// 锁恢复后只清理已经没有执行者的钱包，保留在途的手动和绑定刷新。
func (s *Service) runScheduler(conn *pgx.Conn) {
	delay := time.Second
	for {
		if conn != nil {
			err := s.scheduleLoop(conn)
			_ = conn.Close(context.Background())
			if s.ctx.Err() != nil {
				return
			}
			slog.ErrorContext(s.ctx, "collection scheduler connection lost", "reason", applog.FailureReason(err))
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(delay):
		}
		ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
		var err error
		conn, err = s.acquireSchedulerLock(ctx)
		if err == nil {
			if err = s.recoverOrphanedWallets(ctx); err != nil {
				_ = conn.Close(ctx)
				conn = nil
			}
		}
		cancel()
		if err != nil {
			delay = min(delay*2, time.Minute)
			continue
		}
		slog.InfoContext(s.ctx, "collection scheduler lock restored")
		delay = time.Second
	}
}

func (s *Service) scheduleLoop(lock *pgx.Conn) error {
	var checked time.Time
	lease, cancelLease := context.WithCancel(s.ctx)
	var nextRecent, nextHistory time.Time
	var backfillDone chan struct{}
	defer func() {
		cancelLease()
		if backfillDone != nil {
			<-backfillDone
		}
	}()
	for s.ctx.Err() == nil {
		pingCtx, stopPing := context.WithTimeout(s.ctx, 10*time.Second)
		pingErr := lock.Ping(pingCtx)
		stopPing()
		if pingErr != nil {
			return pingErr
		}
		now := s.now()
		slot := now.Truncate(collectionInterval)
		wait := min(time.Second, slot.Add(collectionInterval).Sub(now))
		if !checked.Equal(slot) {
			ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
			err := s.collectPeriod(ctx, slot, now)
			cancel()
			if err == nil {
				checked = slot
			} else if err != errPersistRefresh && err != errSlotPending && s.ctx.Err() == nil {
				slog.ErrorContext(s.ctx, "schedule collection failed", "slot", slot, "reason", applog.FailureReason(err))
			}
		}
		if s.backfill != nil {
			select {
			case <-backfillDone:
				backfillDone = nil
			default:
			}
			if backfillDone == nil && (!now.Before(nextRecent) || !now.Before(nextHistory)) {
				historyDue := !now.Before(nextHistory)
				nextRecent = now.Add(recentClosingCheck)
				if historyDue {
					nextHistory = now.Add(historicalClosingCheck)
				}
				backfillDone = make(chan struct{})
				go s.scheduledClosingCheck(lease, now, historyDue, backfillDone)
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-s.ctx.Done():
			timer.Stop()
			return s.ctx.Err()
		}
	}
	return s.ctx.Err()
}

func (s *Service) scheduledClosingCheck(ctx context.Context, now time.Time, historyDue bool, done chan<- struct{}) {
	defer close(done)
	if err := s.CheckClosingPrices(ctx, now, historyDue); err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "closing price backfill stopped", "reason", applog.FailureReason(err))
	}
}

func (s *Service) collectPeriod(ctx context.Context, slot, now time.Time) error {
	boundary := time.Time{}
	if slot.Equal(dayStart(slot)) && now.Sub(slot) < observationWindow {
		var committed bool
		if err := s.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bifrost.current_batches WHERE day_close_at=$1)", slot).Scan(&committed); err != nil {
			return err
		}
		if !committed {
			boundary = slot
		}
	}
	ids, err := s.AllAccounts(ctx)
	if err != nil {
		return err
	}
	expected, err := s.accountScopes(ctx, ids)
	if err != nil {
		return err
	}
	if boundary.IsZero() && s.independent == nil {
		missing := make([]string, 0, len(ids))
		for _, id := range ids {
			var observed bool
			scopes := expected[id].Scopes
			// 存在完整的数量观测即可跳过；缺 USD 价格无法靠短时间重启修复。
			err := s.pool.QueryRow(ctx, `SELECT EXISTS(
				SELECT 1 FROM bifrost.current_batches b
				JOIN bifrost.current_runs r ON r.batch_id=b.id
				WHERE b.requested_at >= $1 AND b.requested_at < $2
					AND r.account_id=$3 AND r.wallet=ANY($4) AND r.quantity_complete
				GROUP BY b.id
				HAVING count(*)=$5 AND max(r.observed_at)-min(r.observed_at)<=interval '2 minutes'
			)`, slot, slot.Add(collectionInterval), id, scopes, len(scopes)).Scan(&observed)
			if err != nil {
				return err
			}
			if !observed {
				missing = append(missing, id)
			}
		}
		ids = missing
	}
	// 如果刚列出的账号被停用或其凭据失效，允许其它账号和钱包继续采集。
	tasks, err := s.startRefresh(ctx, ids, nil, expected, boundary, scheduledRefresh, slot)
	if err != nil {
		return err
	}
	if s.independent != nil {
		for _, task := range tasks {
			if task.TargetAt == nil || !task.TargetAt.Equal(slot) {
				// 等上一刻钟的在途钱包结束后再确认本刻钟。
				return errSlotPending
			}
		}
	}
	return nil
}

func (s *Service) CollectBound(id string) {
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
		defer cancel()
		if _, err := s.refresh(ctx, []string{id}, nil, time.Time{}, bindingRefresh); err != nil && err != errPersistRefresh && s.ctx.Err() == nil {
			slog.ErrorContext(ctx, "schedule collection after account binding failed", "account_id", id, "reason", applog.FailureReason(err))
		}
	}()
}
