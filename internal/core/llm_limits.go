package core

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// What keeps the cost of the LLM modules bounded and a failing service from
// being asked for every message.

// LLMSettings are the limits shared by every LLM filter and annotator.
type LLMSettings struct {
	// Calls to a model at once, over all steps. Unset means 1. A message waits for its turn within its module's Timeout.
	MaxConcurrentCalls int `json:",omitempty" jsonschema:"default=1,minimum=0,maximum=100" default:"1"`
	// Requests a day, over all steps. Unset means 5000, 0 means none: no model is asked. The count is kept in the database, so it survives a restart only with Database.Enabled.
	DailyRequestLimit *int `json:",omitempty" jsonschema:"default=5000,minimum=0,maximum=2147483647" default:"5000"`
	// Tokens a day, over all steps, prompt and reply together. 0 means none: no model is asked. Unset means 2000000: about 600 messages with both an LLM filter and an annotator, or 1,900 with a filter alone, as measured with Claude models in December 2026. 1,000 messages with both then cost about $0.60 on Claude Haiku 5.5 and $11.50 on Claude Sonnet 5.6; a local model costs nothing. DailyRequestLimit counts each call, two a message with both.
	DailyTokenLimit *int `json:",omitempty" jsonschema:"default=2000000,minimum=0,maximum=2147483647" default:"2000000"`
	// Write each request to a model and its reply to the log. They hold message text.
	LogPrompts bool `json:",omitempty" jsonschema:"default=false" default:"false"`
}

const (
	defaultDailyRequests = 5000
	defaultDailyTokens   = 2_000_000
	// Failures in a row before a service is left alone, and for how long.
	BreakerFailures = 5
	BreakerPause    = time.Minute
	// Replies kept for text that comes again.
	replyCacheSize = 1000
)

// Since the start, for the log.
var LLMRequests, LLMCacheHits, LLMFailures, LLMSkipped atomic.Uint64

// LLMStats ends the line of counts, with nothing when no model was used.
func LLMStats() string {
	requests, hits, failures, skipped := LLMRequests.Load(), LLMCacheHits.Load(), LLMFailures.Load(), LLMSkipped.Load()
	if requests+hits+failures+skipped == 0 {
		return ""
	}
	return Content(", LLM: %d requests, %d from the cache, %d failed, %d skipped", requests, hits, failures, skipped)
}

// LLMUsage is what one day used of the daily limits.
type LLMUsage struct {
	Day      string `gorm:"primaryKey;size:10"`
	Requests int64
	Tokens   int64
}

var ErrLLMCap = errors.New("the daily LLM limit is reached")

// The last day the limit was said to be reached.
var llmCapDay atomic.Value

// reservation is a call counted before it is made, at the most it can use, so
// that calls in flight cannot go past the limit together.
type reservation struct {
	day    string
	tokens int64
}

// ReserveLLM counts one request of at most tokens against today's limits.
func ReserveLLM(tokens int64) (*reservation, error) {
	requests, allTokens := defaultDailyRequests, defaultDailyTokens
	if limit := Settings.LLM.DailyRequestLimit; limit != nil {
		requests = *limit
	}
	if limit := Settings.LLM.DailyTokenLimit; limit != nil {
		allTokens = *limit
	}
	day := time.Now().In(DisplayZone()).Format(time.DateOnly)
	if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&LLMUsage{Day: day}).Error; err != nil {
		return nil, fmt.Errorf("unable to count the request, so it is not made: %w", err)
	}
	// One statement, so that it holds for several workers and several programs
	// sharing a database.
	update := DB.Model(&LLMUsage{}).
		Where("day = ? AND requests < ? AND tokens + ? <= ?", day, requests, tokens, allTokens).
		Updates(map[string]any{"requests": gorm.Expr("requests + 1"), "tokens": gorm.Expr("tokens + ?", tokens)})
	if update.Error != nil {
		return nil, fmt.Errorf("unable to count the request, so it is not made: %w", update.Error)
	}
	if update.RowsAffected == 0 {
		if llmCapDay.Swap(day) != day {
			log.Warn(Attention("the daily LLM limit is reached: messages go on without the model for the rest of the day"))
		}
		return nil, ErrLLMCap
	}
	return &reservation{day: day, tokens: tokens}, nil
}

func (r *reservation) adjust(requests, tokens int64) {
	err := DB.Model(&LLMUsage{}).Where("day = ?", r.day).Updates(map[string]any{
		"requests": gorm.Expr("requests + ?", requests),
		"tokens":   gorm.Expr("tokens + ?", tokens),
	}).Error
	if err != nil {
		log.Warn(Attention("unable to count what an LLM request used: %v", err))
	}
}

// Used replaces the reserved tokens with what the service reported. With no
// report the reservation stands.
func (r *reservation) Used(tokens int64) {
	if tokens > 0 {
		r.adjust(0, tokens-r.tokens)
	}
}

// refused releases the tokens of a call the service answered with an error. The
// request still counts.
func (r *reservation) refused() { r.adjust(0, -r.tokens) }

// NotSent takes back a call that never reached the service.
func (r *reservation) NotSent() { r.adjust(-1, -r.tokens) }

// settle counts what a request used: tokens is what the service reported, err
// how the request failed.
func (r *reservation) settle(tokens int64, err error) {
	var connection connectionError
	var status *StatusError
	switch {
	case errors.As(err, &connection) && connection.unsent:
		r.NotSent()
	// A failure told inside a stream may come with what was used.
	case errors.As(err, &status) && tokens <= 0:
		r.refused()
	default:
		// After a timeout the service may still have used them.
		r.Used(tokens)
	}
}

// LLMBreaker stops the calls to a service that keeps failing, and lets one
// through after a pause to see whether it is back. It also stops them for as long
// as a service's Retry-After asks.
type LLMBreaker struct {
	lock     sync.Mutex
	failures int
	until    time.Time
	// Until when Retry-After asked for no calls. A success does not end it.
	asked time.Time
	Now   func() time.Time
}

// Open tells whether calls are stopped for now.
func (b *LLMBreaker) Open() bool {
	b.lock.Lock()
	defer b.lock.Unlock()
	return b.stopped()
}

// Failing tells whether the service has failed BreakerFailures times in a row.
func (b *LLMBreaker) Failing() bool {
	b.lock.Lock()
	defer b.lock.Unlock()
	return b.failures >= BreakerFailures
}

func (b *LLMBreaker) stopped() bool {
	now := b.Now()
	return now.Before(b.until) || now.Before(b.asked)
}

func (b *LLMBreaker) Allow() bool {
	b.lock.Lock()
	defer b.lock.Unlock()
	if b.stopped() {
		return false
	}
	if b.failures >= BreakerFailures {
		b.until = b.Now().Add(BreakerPause)
	}
	return true
}

// Failed counts a failure. retryAfter is what the service asked for, or 0.
func (b *LLMBreaker) Failed(retryAfter time.Duration) {
	b.lock.Lock()
	defer b.lock.Unlock()
	b.failures++
	if asked := b.Now().Add(retryAfter); retryAfter > 0 && asked.After(b.asked) {
		b.asked = asked
	}
	if b.failures >= BreakerFailures {
		b.until = b.Now().Add(BreakerPause)
		if b.failures == BreakerFailures {
			log.Warn(Attention("an LLM service failed %d times in a row: asking it at most once a minute until it answers", BreakerFailures))
		}
	}
}

func (b *LLMBreaker) Succeeded() {
	b.lock.Lock()
	defer b.lock.Unlock()
	b.failures, b.until = 0, time.Time{}
}

// replyCache keeps the newest replies, so that the same text is not asked about
// twice.
type replyCache struct {
	lock    sync.Mutex
	replies map[string]string
	// The keys, oldest first from next once the cache is full.
	keys []string
	next int
	size int
}

func NewReplyCache(size int) *replyCache {
	return &replyCache{replies: map[string]string{}, size: size}
}

func (c *replyCache) Get(key string) (string, bool) {
	c.lock.Lock()
	defer c.lock.Unlock()
	reply, ok := c.replies[key]
	return reply, ok
}

func (c *replyCache) Put(key, reply string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if _, ok := c.replies[key]; !ok {
		if len(c.keys) < c.size {
			c.keys = append(c.keys, key)
		} else {
			delete(c.replies, c.keys[c.next])
			c.keys[c.next] = key
			c.next = (c.next + 1) % c.size
		}
	}
	c.replies[key] = reply
}
