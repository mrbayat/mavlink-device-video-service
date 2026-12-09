package kafka

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/IBM/sarama"
)

// MessageHandler processes one Kafka value. A nil return marks the offset.
// A non-nil return leaves the offset unmarked so the message is retried.
type MessageHandler func(ctx context.Context, value []byte) error

// Consumer reads one topic until Close or ctx is cancelled.
type Consumer struct {
	group   sarama.ConsumerGroup
	topic   string
	handle  MessageHandler
	cancel  context.CancelFunc
	done    chan struct{}
	drained chan struct{}
	log     *slog.Logger
}

// Consume starts a consumer group on the shared client. topic and groupID must be non-empty.
// Each video-control process should pass its own groupID so it reads from the oldest offset.
func (c *Client) Consume(ctx context.Context, topic, groupID string, handle MessageHandler, log *slog.Logger) (*Consumer, error) {
	if c == nil || c.inner == nil {
		return nil, errors.New("kafka: closed client")
	}
	topic = strings.TrimSpace(topic)
	groupID = strings.TrimSpace(groupID)
	if topic == "" || groupID == "" {
		return nil, errors.New("kafka: topic and group id required")
	}
	if handle == nil {
		return nil, errors.New("kafka: handler required")
	}
	if ctx == nil {
		return nil, errors.New("kafka: context required")
	}
	group, err := sarama.NewConsumerGroupFromClient(groupID, c.inner)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	cons := &Consumer{
		group:   group,
		topic:   topic,
		handle:  handle,
		cancel:  cancel,
		done:    make(chan struct{}),
		drained: make(chan struct{}),
		log:     log,
	}
	go cons.drain()
	go cons.loop(ctx)
	return cons, nil
}

func (c *Consumer) loop(ctx context.Context) {
	defer close(c.done)
	handler := groupHandler{handle: c.handle}
	for {
		err := c.group.Consume(ctx, []string{c.topic}, handler)
		if ctx.Err() != nil {
			return
		}
		if err != nil && c.log != nil {
			c.log.Warn("kafka consume", "err", err.Error())
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (c *Consumer) drain() {
	defer close(c.drained)
	for err := range c.group.Errors() {
		if err != nil && c.log != nil {
			c.log.Warn("kafka group", "err", err.Error())
		}
	}
}

// Close stops the consume loop and the group. The shared Client stays open.
func (c *Consumer) Close() error {
	if c == nil {
		return nil
	}
	if c.cancel != nil {
		c.cancel()
	}
	if c.done != nil {
		<-c.done
	}
	var err error
	if c.group != nil {
		err = c.group.Close()
	}
	if c.drained != nil {
		<-c.drained
	}
	return err
}

// Deliver calls handle for each value and stops on the first error.
// The consumer marks an offset only after the handler returns nil.
func Deliver(ctx context.Context, handle MessageHandler, values ...[]byte) error {
	if handle == nil {
		return errors.New("kafka: handler required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, v := range values {
		if err := handle(ctx, v); err != nil {
			return err
		}
	}
	return nil
}

type groupHandler struct {
	handle MessageHandler
}

func (groupHandler) Setup(sarama.ConsumerGroupSession) error   { return nil }
func (groupHandler) Cleanup(sarama.ConsumerGroupSession) error { return nil }

func (h groupHandler) ConsumeClaim(sess sarama.ConsumerGroupSession, claim sarama.ConsumerGroupClaim) error {
	for {
		select {
		case <-sess.Context().Done():
			return nil
		case msg, ok := <-claim.Messages():
			if !ok {
				return nil
			}
			if err := h.handle(sess.Context(), msg.Value); err != nil {
				return err
			}
			sess.MarkMessage(msg, "")
		}
	}
}
