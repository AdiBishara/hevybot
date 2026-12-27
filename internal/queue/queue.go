// Package queue provides a durable, broker-backed job queue built on Redis Streams.
//
// The HTTP layer (cmd/bot) depends only on the Publisher interface and pushes jobs;
// a separate worker process (cmd/worker) consumes them. This decouples request
// handling from slow work (Hevy API calls, Gemini generation) and gives us
// at-least-once delivery, bounded retries, and a dead-letter queue for poison jobs.
package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// StreamJobs is the main work stream.
	StreamJobs = "hevybot:jobs"
	// StreamDLQ holds jobs that exhausted their retries (the dead-letter queue).
	StreamDLQ = "hevybot:jobs:dlq"
	// GroupName is the consumer group all workers share.
	GroupName = "workers"
)

// JobType enumerates the kinds of work the bot enqueues.
type JobType string

const (
	// JobWorkoutFeedback: a Hevy workout was created/updated; fetch it, persist it,
	// and send AI coaching feedback. Carries WorkoutID.
	JobWorkoutFeedback JobType = "workout_feedback"
	// JobTelegramCommand: a user sent a text message/command. Carries ChatID and Text.
	JobTelegramCommand JobType = "telegram_command"
	// JobPhotoWorkout: a user sent a photo of a workout board. Carries ChatID and FileID.
	// The worker downloads the image, OCR-parses it, saves a draft, and sends a review message.
	JobPhotoWorkout JobType = "photo_workout"
	// JobCommitWorkout: the user approved a reviewed draft. Carries ChatID and DraftID.
	// The worker resolves/creates Hevy templates and creates the workout in Hevy.
	JobCommitWorkout JobType = "commit_workout"
)

// Job is the serializable unit of work placed on the stream.
// It is deliberately plain data — no contexts or live references — so it can
// survive a process restart inside Redis.
type Job struct {
	Type      JobType `json:"type"`
	WorkoutID string  `json:"workout_id,omitempty"`
	ChatID    int64   `json:"chat_id,omitempty"`
	Text      string  `json:"text,omitempty"`
	FileID    string  `json:"file_id,omitempty"`  // Telegram file id (JobPhotoWorkout)
	DraftID   string  `json:"draft_id,omitempty"` // Redis draft key (JobCommitWorkout)
}

// Publisher is the producer-side dependency used by the HTTP handlers.
// Keeping it an interface lets tests inject a fake instead of a real Redis.
type Publisher interface {
	Publish(ctx context.Context, job Job) error
	Close() error
}

// Handler processes a single job. Returning an error triggers retry/DLQ handling.
type Handler func(ctx context.Context, job Job) error

// RedisBroker is the Redis Streams implementation of Publisher plus the consumer loop.
type RedisBroker struct {
	rdb          *redis.Client
	logger       *slog.Logger
	consumerName string
	maxRetries   int
}

// NewRedisBroker connects to Redis (supports redis:// and rediss:// URLs, e.g. Upstash).
func NewRedisBroker(redisURL string, logger *slog.Logger) (*RedisBroker, error) {
	opt, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("queue: invalid REDIS_URL: %w", err)
	}
	rdb := redis.NewClient(opt)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("queue: redis ping failed: %w", err)
	}

	host, _ := os.Hostname()
	if host == "" {
		host = "worker"
	}

	return &RedisBroker{
		rdb:          rdb,
		logger:       logger,
		consumerName: fmt.Sprintf("%s-%d", host, os.Getpid()),
		maxRetries:   3,
	}, nil
}

// Publish appends a job to the main stream.
func (b *RedisBroker) Publish(ctx context.Context, job Job) error {
	data, err := json.Marshal(job)
	if err != nil {
		return fmt.Errorf("queue: marshal job: %w", err)
	}
	return b.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: StreamJobs,
		Values: map[string]interface{}{"data": data},
	}).Err()
}

// Close releases the Redis connection.
func (b *RedisBroker) Close() error {
	return b.rdb.Close()
}

// EnsureGroup creates the consumer group (and the stream) if they don't exist.
func (b *RedisBroker) EnsureGroup(ctx context.Context) error {
	// "$" means: only deliver messages added after the group is created.
	err := b.rdb.XGroupCreateMkStream(ctx, StreamJobs, GroupName, "$").Err()
	if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("queue: create group: %w", err)
	}
	return nil
}

// Consume blocks and processes jobs until ctx is cancelled. It runs a background
// reclaimer that recovers jobs whose worker died mid-processing. After each job
// it sleeps for throttle (used to respect the Gemini free-tier rate limit).
func (b *RedisBroker) Consume(ctx context.Context, handler Handler, throttle time.Duration) error {
	go b.reclaimLoop(ctx, handler)

	b.logger.Info("queue: consumer started", "consumer", b.consumerName)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		res, err := b.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    GroupName,
			Consumer: b.consumerName,
			Streams:  []string{StreamJobs, ">"},
			Count:    1,
			Block:    5 * time.Second,
		}).Result()
		if err != nil {
			if err == redis.Nil || ctx.Err() != nil {
				continue // no new messages within the block window
			}
			b.logger.Error("queue: read failed", "error", err)
			time.Sleep(time.Second)
			continue
		}

		for _, stream := range res {
			for _, msg := range stream.Messages {
				b.process(ctx, msg, handler)
				if throttle > 0 {
					select {
					case <-time.After(throttle):
					case <-ctx.Done():
						return ctx.Err()
					}
				}
			}
		}
	}
}

// process runs a single message through the handler with bounded retries.
// On success it acks; after exhausting retries (or on an undecodable message)
// it routes the message to the DLQ and acks so it stops being redelivered.
func (b *RedisBroker) process(ctx context.Context, msg redis.XMessage, handler Handler) {
	job, err := decodeJob(msg)
	if err != nil {
		b.logger.Error("queue: undecodable message -> DLQ", "id", msg.ID, "error", err)
		b.toDLQ(ctx, msg, "decode error: "+err.Error())
		b.ack(ctx, msg.ID)
		return
	}

	release := b.holdLease(ctx, msg.ID)
	defer release()

	var lastErr error
	for attempt := 1; attempt <= b.maxRetries; attempt++ {
		if lastErr = handler(ctx, job); lastErr == nil {
			b.ack(ctx, msg.ID)
			return
		}
		b.logger.Warn("queue: job failed, will retry",
			"id", msg.ID, "type", job.Type, "attempt", attempt, "error", lastErr)
		select {
		case <-time.After(time.Duration(attempt) * time.Second):
		case <-ctx.Done():
			return // leave pending; reclaimer will recover it
		}
	}

	b.logger.Error("queue: job exhausted retries -> DLQ", "id", msg.ID, "type", job.Type, "error", lastErr)
	b.toDLQ(ctx, msg, lastErr.Error())
	b.ack(ctx, msg.ID)
}

// reclaimIdle is how long a delivered message must sit untouched before any
// consumer may take it back. Running jobs renew their lease well within it.
const reclaimIdle = 60 * time.Second

// holdLease keeps a running job's message "fresh" until release is called.
// Re-claiming the message for ourselves resets its idle time in Redis, so
// reclaimLoop — in this process or another worker — won't start a second copy
// of a job that is still working. If this process dies, renewals stop, the
// lease lapses after reclaimIdle, and the job is recovered as before.
func (b *RedisBroker) holdLease(ctx context.Context, id string) (release func()) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		t := time.NewTicker(reclaimIdle / 3)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				err := b.rdb.XClaimJustID(ctx, &redis.XClaimArgs{
					Stream:   StreamJobs,
					Group:    GroupName,
					Consumer: b.consumerName,
					Messages: []string{id},
				}).Err()
				if err != nil && ctx.Err() == nil {
					b.logger.Warn("queue: lease renewal failed", "id", id, "error", err)
				}
			}
		}
	}()
	return cancel
}

// reclaimLoop periodically claims messages that were delivered but never acked
// (e.g. their worker crashed) and re-processes them.
func (b *RedisBroker) reclaimLoop(ctx context.Context, handler Handler) {
	ticker := time.NewTicker(reclaimIdle)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			msgs, _, err := b.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{
				Stream:   StreamJobs,
				Group:    GroupName,
				Consumer: b.consumerName,
				MinIdle:  reclaimIdle,
				Start:    "0",
				Count:    10,
			}).Result()
			if err != nil {
				if ctx.Err() == nil {
					b.logger.Error("queue: reclaim failed", "error", err)
				}
				continue
			}
			for _, msg := range msgs {
				b.logger.Info("queue: reclaimed stale job", "id", msg.ID)
				b.process(ctx, msg, handler)
			}
		}
	}
}

func (b *RedisBroker) ack(ctx context.Context, id string) {
	if err := b.rdb.XAck(ctx, StreamJobs, GroupName, id).Err(); err != nil {
		b.logger.Error("queue: ack failed", "id", id, "error", err)
	}
}

func (b *RedisBroker) toDLQ(ctx context.Context, msg redis.XMessage, reason string) {
	data := ""
	if v, ok := msg.Values["data"].(string); ok {
		data = v
	}
	if err := b.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: StreamDLQ,
		Values: map[string]interface{}{
			"data":      data,
			"error":     reason,
			"failed_at": time.Now().UTC().Format(time.RFC3339),
			"origin_id": msg.ID,
		},
	}).Err(); err != nil {
		b.logger.Error("queue: failed to write to DLQ", "id", msg.ID, "error", err)
	}
}

func decodeJob(msg redis.XMessage) (Job, error) {
	var job Job
	raw, ok := msg.Values["data"].(string)
	if !ok {
		return job, fmt.Errorf("missing 'data' field")
	}
	if err := json.Unmarshal([]byte(raw), &job); err != nil {
		return job, err
	}
	if job.Type == "" {
		return job, fmt.Errorf("job has no type")
	}
	return job, nil
}
