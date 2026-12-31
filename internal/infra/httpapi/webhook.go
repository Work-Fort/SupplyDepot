// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	adjutantv1 "github.com/Work-Fort/Proto/gen/go/workfort/adjutant/v1"
	"github.com/Work-Fort/Proto/wire"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

const (
	webhookPath    = "/v1/webhooks/adjutant"
	maxWebhookBody = 1 << 20
	turnFinished   = "turn.finished"
)

// webhook takes in Adjutant's events, as Standard Webhooks. Only a certificate
// can send them: it names the source that a turn is known by, and that a limit
// is believed from.
func (a *API) webhook(w http.ResponseWriter, r *http.Request) (fields, error) {
	p, _ := domain.PrincipalFromContext(r.Context())
	if p.Type != domain.PrincipalMTLS {
		return nil, &badRequest{http.StatusForbidden, "Webhooks are sent with a client certificate"}
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return nil, &badRequest{http.StatusRequestEntityTooLarge, "The event is too large"}
		}
		return nil, badf("The body can't be read")
	}
	id := r.Header.Get(wire.HeaderWebhookID)
	if id == "" {
		return nil, badf("An event has a %s header", wire.HeaderWebhookID)
	}
	if len(a.WebhookKeys) > 0 && !signed(a.WebhookKeys, r.Header, body) {
		return nil, &badRequest{http.StatusUnauthorized, "The event's signature is missing or wrong"}
	}
	kind, _, err := wire.PeekStandardWebhook(body)
	if err != nil {
		return nil, badf("The body isn't a Standard Webhooks event")
	}
	if kind != turnFinished {
		// Adjutant sends all its events to every sink, and logs refusals.
		return fields{"ok": true, "ignored": true}, nil
	}
	turn, err := readTurn(body)
	if err != nil {
		return nil, err
	}
	if turn.EventID != "" && turn.EventID != id {
		return nil, badf("The event's event_id isn't its %s", wire.HeaderWebhookID)
	}
	turn.Source, turn.EventID = p.Name, id
	added, err := a.Hub.Turn(r.Context(), turn)
	if err != nil {
		if hungUp(r, err) {
			return nil, err
		}
		slog.Error("store a turn", "err", err)
		return nil, &badRequest{http.StatusServiceUnavailable, "The event couldn't be stored; send it again"}
	}
	return fields{"ok": true, "duplicate": !added}, nil
}

// signed checks an event's signatures, one of which must be by one of keys. The
// age of webhook-timestamp doesn't matter: the ID is signed too, and an ID is
// taken only once, however late it is sent again.
func signed(keys [][]byte, h http.Header, body []byte) bool {
	for _, key := range keys {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(h.Get(wire.HeaderWebhookID) + "." + h.Get(wire.HeaderWebhookTimestamp) + "."))
		mac.Write(body)
		want := mac.Sum(nil)
		for signature := range strings.FieldsSeq(h.Get(wire.HeaderWebhookSignature)) {
			text, isV1 := strings.CutPrefix(signature, "v1,")
			got, err := base64.StdEncoding.DecodeString(text)
			if isV1 && err == nil && hmac.Equal(got, want) {
				return true
			}
		}
	}
	return false
}

// readTurn reads a turn.finished event. The turn's EventID is the one in the
// body, "" when there is none.
func readTurn(body []byte) (domain.Turn, error) {
	var e adjutantv1.TurnFinished
	_, sent, err := wire.UnmarshalStandardWebhook(body, &e)
	if err != nil {
		return domain.Turn{}, badf("The body isn't a %s event", turnFinished)
	}
	labels := e.GetLabels()
	t := domain.Turn{
		EventID: e.GetMeta().GetMetadata().GetFields()["event_id"].GetStringValue(),
		Attribution: domain.UsageAttribution{
			AgentID: e.GetAgentId(), Runtime: e.GetRuntime(),
			Flow: domain.FlowOwnership{TeamID: labels["flow_team_id"], ProjectID: labels["flow_project_id"],
				InstanceID: labels["flow_instance"]},
			WorkItemID: labels["work_item"], WorkerRunID: labels["flow_worker_run"], TurnID: e.GetTurnId(),
		},
		AgentName: e.GetAgentName(), Harness: e.GetHarness(), Provider: e.GetProvider(), Account: e.GetAccount(),
		Model: e.GetModel(), Session: e.GetSessionId(), Project: labels["project"], Status: e.GetStatus(),
		FinishedAt: sent.UnixMilli(),
	}
	for at, stamp := range map[*int64]*timestamppb.Timestamp{&t.StartedAt: e.GetStartedAt(), &t.FinishedAt: e.GetFinishedAt()} {
		if stamp != nil {
			*at = stamp.AsTime().UnixMilli()
		}
	}
	if t.StartedAt < 0 || t.FinishedAt <= 0 || max(t.StartedAt, t.FinishedAt) > domain.MaxTime {
		return t, badf("The turn's times can't be right")
	}
	if d := e.GetDuration(); d != nil {
		ms := d.AsDuration().Milliseconds()
		t.DurationMS = &ms
	}
	if c := e.GetTokens(); c != nil {
		count := func(n *uint32) *int64 {
			if n == nil {
				return nil
			}
			v := int64(*n)
			return &v
		}
		t.Tokens = domain.TurnTokens{Input: count(c.InputTokens), CachedInput: count(c.CachedInputTokens),
			Output: count(c.OutputTokens), Reasoning: count(c.ReasoningTokens), Total: count(c.TotalTokens)}
	}
	return t, nil
}
