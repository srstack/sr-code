package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/hook"
)

// Only a live publication can register a question. Re-reading an old
// transcript, paging or reconnecting never reissues a request.
func (r *Router) offerQuestion(id, sendID string, part core.TurnPart) {
	questions := make([]map[string]any, 0, len(part.Questions))
	for i, q := range part.Questions {
		if strings.TrimSpace(q.Title) == "" {
			return
		}
		options := make([]map[string]string, 0, len(q.Options))
		for _, label := range q.Options {
			options = append(options, map[string]string{"label": label})
		}
		questions = append(questions, map[string]any{"id": fmt.Sprint(i), "question": q.Title, "options": options})
	}
	input, _ := json.Marshal(map[string]any{"question_id": part.QuestionID, "questions": questions})
	r.hooks.OfferQuestion(id, input, func(request string, answer hook.Response) error {
		var lines []string
		for i, q := range part.Questions {
			text := answer.Answers[q.Title]
			if values := answer.Values[fmt.Sprint(i)]; len(values) > 0 {
				text = values[0]
			}
			if strings.TrimSpace(text) == "" {
				return errors.New("each question needs an answer")
			}
			lines = append(lines, fmt.Sprintf("Question: %s\nAnswer: %s", q.Title, text))
		}
		return r.answerQuestion(id, sendID, part.QuestionTurn, request, strings.Join(lines, "\n\n"))
	})
}

type turnSteerer interface {
	Steer(context.Context, string, string, string) error
}

func (r *Router) answerQuestion(id, sendID, turnID, request, text string) error {
	r.sendMu.Lock()
	tok := r.activeSend[id]
	running := tok != nil
	changed := running && (tok.id != sendID || tok.stopping || tok.finished)
	r.sendMu.Unlock()
	if changed {
		return ErrTurnChanged
	}
	if !running {
		// A finished async turn no longer has a pending RPC. Continue the
		// conversation only if no newer send has taken ownership meanwhile.
		_, err := r.submit(id, "", pendingSend{QueueItem: QueueItem{Text: text}, web: true, question: request})
		return err
	}
	rt, ok := r.backends["codex"].Runtime.(turnSteerer)
	if !ok || turnID == "" {
		return errors.New("wait for this turn to finish before answering")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Never queue a second copy after an ambiguous RPC failure.
	return rt.Steer(ctx, id, turnID, text)
}
