package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	jevURL          = "https://openrouter.ai/api/alpha/decisions"
	jevDefaultModel = "typesafe/jev-1.14"
	jevAttempts     = 3
)

// Question is one Jev question in the OpenRouter Decisions request shape.
type Question struct {
	Type         string            `json:"type"`
	Instructions map[string]string `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"`
}

// Answer is one Jev answer. Noul answers fill Noul. Choice answers fill Choice and Probabilities.
type Answer struct {
	Type          string             `json:"type"`
	Noul          *float64           `json:"noul,omitempty"`
	Choice        string             `json:"choice,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
}

// Decision is the validated result of one Jev call.
type Decision struct {
	Answers   map[string]Answer
	Model     string
	Cost      *float64
	LatencyMS int64
}

// JevClient calls Jev through the OpenRouter Decisions route.
type JevClient struct {
	apiKey string
	model  string
	http   *http.Client
	url    string
}

func newJevClient(apiKey, model string) *JevClient {
	if model == "" {
		model = jevDefaultModel
	}
	return &JevClient{apiKey: apiKey, model: model, http: &http.Client{}, url: jevURL}
}

type jevResponse struct {
	Model   string            `json:"model"`
	Answers map[string]Answer `json:"answers"`
	Usage   struct {
		Cost *float64 `json:"cost"`
	} `json:"usage"`
}

type permanentError struct{ msg string }

func (e permanentError) Error() string { return e.msg }

// Decide sends one request and retries transient failures until ctx ends.
func (c *JevClient) Decide(ctx context.Context, state any, questions map[string]Question) (Decision, error) {
	if c.apiKey == "" {
		return Decision{}, errors.New("jev: OPENROUTER_API_KEY is not set")
	}
	body, err := json.Marshal(map[string]any{"model": c.model, "state": state, "questions": questions})
	if err != nil {
		return Decision{}, fmt.Errorf("jev: encode request: %w", err)
	}
	start := time.Now()
	var last error
	for attempt := 0; attempt < jevAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return Decision{}, fmt.Errorf("jev: %w (last error: %v)", ctx.Err(), last)
			case <-time.After(time.Duration(attempt*250) * time.Millisecond):
			}
		}
		resp, err := c.post(ctx, body)
		if err != nil {
			last = err
			var perm permanentError
			if errors.As(err, &perm) || ctx.Err() != nil {
				return Decision{}, err
			}
			continue
		}
		if err := validateAnswers(resp.Answers, questions); err != nil {
			return Decision{}, fmt.Errorf("jev: invalid receipt: %w", err)
		}
		return Decision{
			Answers:   resp.Answers,
			Model:     resp.Model,
			Cost:      resp.Usage.Cost,
			LatencyMS: time.Since(start).Milliseconds(),
		}, nil
	}
	return Decision{}, fmt.Errorf("jev: %d attempts failed: %w", jevAttempts, last)
}

func (c *JevClient) post(ctx context.Context, body []byte) (jevResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return jevResponse{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return jevResponse{}, fmt.Errorf("jev: request: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return jevResponse{}, fmt.Errorf("jev: read response: %w", err)
	}
	switch {
	case res.StatusCode == http.StatusOK:
	case res.StatusCode == 400 || res.StatusCode == 401 || res.StatusCode == 402 ||
		res.StatusCode == 403 || res.StatusCode == 404 || res.StatusCode == 422:
		return jevResponse{}, permanentError{fmt.Sprintf("jev: HTTP %d (permanent): %s", res.StatusCode, truncate(string(raw), 200))}
	default:
		return jevResponse{}, fmt.Errorf("jev: HTTP %d", res.StatusCode)
	}
	var out jevResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return jevResponse{}, fmt.Errorf("jev: decode response: %w", err)
	}
	return out, nil
}

// validateAnswers checks that every question has an answer of the right shape.
func validateAnswers(answers map[string]Answer, questions map[string]Question) error {
	if len(answers) != len(questions) {
		return fmt.Errorf("got %d answers for %d questions", len(answers), len(questions))
	}
	for id, q := range questions {
		a, ok := answers[id]
		if !ok {
			return fmt.Errorf("%s: no answer", id)
		}
		switch q.Type {
		case "noul":
			if a.Noul == nil || *a.Noul < 0 || *a.Noul > 1 {
				return fmt.Errorf("%s: noul is missing or out of range", id)
			}
		case "choice":
			if _, ok := q.Criteria[a.Choice]; !ok {
				return fmt.Errorf("%s: choice %q is not an option", id, a.Choice)
			}
			if len(a.Probabilities) != len(q.Criteria) {
				return fmt.Errorf("%s: probabilities do not match options", id)
			}
			for option := range a.Probabilities {
				if _, ok := q.Criteria[option]; !ok {
					return fmt.Errorf("%s: unknown option %q", id, option)
				}
			}
		default:
			return fmt.Errorf("%s: unsupported question type %q", id, q.Type)
		}
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
