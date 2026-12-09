// Package kafka consumes policy events with the same IBM Sarama settings as the Router.
package kafka

import (
	"errors"
	"strings"
	"time"

	"github.com/IBM/sarama"
)

var errNoBrokers = errors.New("kafka: no brokers")

// Client is a broker connection used by the policy consumer.
type Client struct {
	inner sarama.Client
}

// ApplySASL enables SASL PLAIN on sc when both username and password are set.
// Matches mavlink-device-router-service/internal/kafka/client.go Open().
func ApplySASL(sc *sarama.Config, username, password string) {
	if username != "" && password != "" {
		sc.Net.SASL.Enable = true
		sc.Net.SASL.Handshake = true
		sc.Net.SASL.Mechanism = sarama.SASLTypePlaintext
		sc.Net.SASL.User = username
		sc.Net.SASL.Password = password
	}
}

// Open dials brokers. An empty broker list does not touch the network.
// Consumer offsets start at the oldest message for a new group.
func Open(brokers []string, timeout time.Duration, username, password string) (*Client, error) {
	if len(brokers) == 0 {
		return nil, errNoBrokers
	}
	for _, b := range brokers {
		if strings.TrimSpace(b) == "" {
			return nil, errNoBrokers
		}
	}
	sc := sarama.NewConfig()
	sc.Net.DialTimeout = timeout
	sc.Net.ReadTimeout = timeout
	sc.Net.WriteTimeout = timeout
	sc.Version = sarama.V2_8_0_0
	sc.Metadata.AllowAutoTopicCreation = false
	sc.Consumer.Return.Errors = true
	sc.Consumer.Offsets.Initial = sarama.OffsetOldest
	sc.Consumer.Group.Rebalance.GroupStrategies = []sarama.BalanceStrategy{sarama.NewBalanceStrategyRange()}
	// Same rule as the Router (internal/kafka/client.go): SASL PLAIN only when
	// both username and password are non-empty. No Kafka TLS.
	ApplySASL(sc, username, password)
	c, err := sarama.NewClient(brokers, sc)
	if err != nil {
		return nil, err
	}
	if len(c.Brokers()) == 0 {
		_ = c.Close()
		return nil, errors.New("kafka: no reachable brokers")
	}
	return &Client{inner: c}, nil
}

// Close drops the broker client. A nil client is not an error.
func (c *Client) Close() error {
	if c == nil || c.inner == nil {
		return nil
	}
	return c.inner.Close()
}
