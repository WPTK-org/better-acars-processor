package main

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
	MaxConcurrentCalls int `json:",omitempty" jsonschema:"default=1,minimum=0" default:"1"`
	// Requests a day, over all steps. Unset means 1000. The count is kept in the database, so it survives a restart only with Database.Enabled.
	DailyRequestLimit int `json:",omitempty" jsonschema:"default=1000,minimum=0" default:"1000"`
	// Tokens a day, over all steps, prompt and reply together. Unset means 500000.
	DailyTokenLimit int `json:",omitempty" jsonschema:"default=500000,minimum=0" default:"500000"`
	// Write each request to a model and its reply to the log. They hold message text.
	LogPrompts bool `json:",omitempty" jsonschema:"default=false" default:"false"`
}

const (
	defaultDailyRequests = 1000
	defaultDailyTokens   = 500_000
	// Failures in a row before a service is left alone, and for how long.
	breakerFailures = 5
	breakerPause    = time.Minute
	// Replies kept for text that comes again.
	replyCacheSize = 1000
)

// Since the start, for the log.
var llmRequests, llmCacheHits, llmFailures, llmSkipped atomic.Uint64

// llmStats ends the line of counts, with nothing when no model was used.
func llmStats() string {
	requests, hits, failures, skipped := llmRequests.Load(), llmCacheHits.Load(), llmFailures.Load(), llmSkipped.Load()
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

var errLLMCap = errors.New("the daily LLM limit is reached")

// The last day the limit was said to be reached.
var llmCapDay atomic.Value

// reservation is a call counted before it is made, at the most it can use, so
// that calls in flight cannot go past the limit together.
type reservation struct {
	day    string
	tokens int64
}

// reserveLLM counts one request of at most tokens against today's limits.
func reserveLLM(tokens int64) (*reservation, error) {
	limits := config.ACARSProcessorSettings.LLM
	requests, allTokens := int64(limits.DailyRequestLimit), int64(limits.DailyTokenLimit)
	if requests == 0 {
		requests = defaultDailyRequests
	}
	if allTokens == 0 {
		allTokens = defaultDailyTokens
	}
	day := time.Now().In(displayZone()).Format(time.DateOnly)
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&LLMUsage{Day: day}).Error; err != nil {
		return nil, fmt.Errorf("unable to count the request, so it is not made: %w", err)
	}
	// One statement, so that it holds for several workers and several programs
	// sharing a database.
	update := db.Model(&LLMUsage{}).
		Where("day = ? AND requests < ? AND tokens + ? <= ?", day, requests, tokens, allTokens).
		Updates(map[string]any{"requests": gorm.Expr("requests + 1"), "tokens": gorm.Expr("tokens + ?", tokens)})
	if update.Error != nil {
		return nil, fmt.Errorf("unable to count the request, so it is not made: %w", update.Error)
	}
	if update.RowsAffected == 0 {
		if llmCapDay.Swap(day) != day {
			log.Warn(Attention("the daily LLM limit is reached: messages go on without the model until tomorrow"))
		}
		return nil, errLLMCap
	}
	return &reservation{day: day, tokens: tokens}, nil
}

func (r *reservation) adjust(requests, tokens int64) {
	err := db.Model(&LLMUsage{}).Where("day = ?", r.day).Updates(map[string]any{
		"requests": gorm.Expr("requests + ?", requests),
		"tokens":   gorm.Expr("tokens + ?", tokens),
	}).Error
	if err != nil {
		log.Warn(Attention("unable to count what an LLM request used: %v", err))
	}
}

// used replaces the reserved tokens with what the service reported. With no
// report the reservation stands.
func (r *reservation) used(tokens int64) {
	if tokens > 0 {
		r.adjust(0, tokens-r.tokens)
	}
}

// refused releases the tokens of a call the service answered with an error. The
// request still counts.
func (r *reservation) refused() { r.adjust(0, -r.tokens) }

// notSent takes back a call that never reached the service.
func (r *reservation) notSent() { r.adjust(-1, -r.tokens) }

// llmBreaker stops the calls to a service that keeps failing, and lets one
// through after a pause to see whether it is back. It also stops them for as long
// as a service's Retry-After asks.
type llmBreaker struct {
	lock     sync.Mutex
	failures int
	until    time.Time
	// Until when Retry-After asked for no calls. A success does not end it.
	asked time.Time
	now   func() time.Time
}

// open tells whether calls are stopped for now.
func (b *llmBreaker) open() bool {
	b.lock.Lock()
	defer b.lock.Unlock()
	return b.stopped()
}

func (b *llmBreaker) stopped() bool {
	now := b.now()
	return now.Before(b.until) || now.Before(b.asked)
}

func (b *llmBreaker) allow() bool {
	b.lock.Lock()
	defer b.lock.Unlock()
	if b.stopped() {
		return false
	}
	if b.failures >= breakerFailures {
		b.until = b.now().Add(breakerPause)
	}
	return true
}

// failed counts a failure. retryAfter is what the service asked for, or 0.
func (b *llmBreaker) failed(retryAfter time.Duration) {
	b.lock.Lock()
	defer b.lock.Unlock()
	b.failures++
	if asked := b.now().Add(retryAfter); retryAfter > 0 && asked.After(b.asked) {
		b.asked = asked
	}
	if b.failures >= breakerFailures {
		b.until = b.now().Add(breakerPause)
		if b.failures == breakerFailures {
			log.Warn(Attention("an LLM service failed %d times in a row: asking it at most once a minute until it answers", breakerFailures))
		}
	}
}

func (b *llmBreaker) succeeded() {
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

func newReplyCache(size int) *replyCache {
	return &replyCache{replies: map[string]string{}, size: size}
}

func (c *replyCache) get(key string) (string, bool) {
	c.lock.Lock()
	defer c.lock.Unlock()
	reply, ok := c.replies[key]
	return reply, ok
}

func (c *replyCache) put(key, reply string) {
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
