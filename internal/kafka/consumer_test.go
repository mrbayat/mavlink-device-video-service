package kafka

import (
	"context"
	"errors"
	"testing"
)

func TestConsume_RequiresFields(t *testing.T) {
	t.Parallel()
	var c *Client
	h := func(context.Context, []byte) error { return nil }
	if _, err := c.Consume(context.Background(), "topic", "group", h, nil); err == nil {
		t.Fatal("nil client accepted")
	}
	c = &Client{}
	if _, err := c.Consume(context.Background(), "", "group", h, nil); err == nil {
		t.Fatal("empty topic accepted")
	}
	if _, err := c.Consume(context.Background(), "topic", "", h, nil); err == nil {
		t.Fatal("empty group accepted")
	}
	if _, err := c.Consume(context.Background(), "topic", "group", nil, nil); err == nil {
		t.Fatal("nil handler accepted")
	}
}

func TestClose_NilConsumer(t *testing.T) {
	t.Parallel()
	var c *Consumer
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDeliver_StopsOnError(t *testing.T) {
	t.Parallel()
	var n int
	h := func(context.Context, []byte) error {
		n++
		if n == 2 {
			return errors.New("boom")
		}
		return nil
	}
	err := Deliver(context.Background(), h, []byte("a"), []byte("b"), []byte("c"))
	if err == nil || n != 2 {
		t.Fatalf("err=%v n=%d", err, n)
	}
	if err := Deliver(context.Background(), nil); err == nil {
		t.Fatal("nil handler")
	}
}

func TestOpen_NoBrokers(t *testing.T) {
	t.Parallel()
	if _, err := Open(nil, 0, "", ""); err == nil {
		t.Fatal("expected error")
	}
	if _, err := Open([]string{" "}, 0, "", ""); err == nil {
		t.Fatal("blank broker")
	}
	if _, err := Open([]string{"127.0.0.1:1"}, 0, "only-user", ""); err == nil {
		t.Fatal("partial sasl")
	}
}
