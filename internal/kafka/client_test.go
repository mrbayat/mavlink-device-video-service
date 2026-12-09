package kafka

import (
	"testing"

	"github.com/IBM/sarama"
)

func TestApplySASLMatchesRouter(t *testing.T) {
	sc := sarama.NewConfig()
	ApplySASL(sc, "", "")
	if sc.Net.SASL.Enable {
		t.Fatal("empty creds must not enable SASL")
	}
	ApplySASL(sc, "user", "")
	if sc.Net.SASL.Enable {
		t.Fatal("username alone must not enable SASL (Router uses &&)")
	}
	ApplySASL(sc, "", "pass")
	if sc.Net.SASL.Enable {
		t.Fatal("password alone must not enable SASL")
	}
	ApplySASL(sc, "mavlink", "secret")
	if !sc.Net.SASL.Enable {
		t.Fatal("both set must enable SASL")
	}
	if sc.Net.SASL.Mechanism != sarama.SASLTypePlaintext {
		t.Fatalf("mechanism=%v", sc.Net.SASL.Mechanism)
	}
	if !sc.Net.SASL.Handshake {
		t.Fatal("handshake required")
	}
	if sc.Net.SASL.User != "mavlink" || sc.Net.SASL.Password != "secret" {
		t.Fatal("creds not applied")
	}
	if sc.Net.TLS.Enable {
		t.Fatal("Kafka TLS must stay off (Router has no Kafka TLS)")
	}
}
