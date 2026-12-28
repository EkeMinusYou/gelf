package ai

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/EkeMinusYou/gelf/internal/config"
)

func writeFakeAgy(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNewClientDispatch(t *testing.T) {
	client, err := NewClient(context.Background(), &config.Config{
		Provider:   config.ProviderAgy,
		AgyCommand: "agy",
	}, "gemini-4-carbon-low")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := client.(*AgyClient); !ok {
		t.Fatalf("expected *AgyClient, got %T", client)
	}

	vertexClient, err := NewClient(context.Background(), &config.Config{
		Provider:   config.ProviderVertexAI,
		ProjectID:  "test-project",
		Location:   "global",
		APIVersion: "v1",
	}, "gemini-3.8-flash")
	if err != nil {
		// In environments without ADC, NewVertexAIClient may fail; verify it didn't dispatch to AgyClient.
		if _, ok := vertexClient.(*AgyClient); ok {
			t.Fatal("unexpected *AgyClient for vertex_ai provider")
		}
		return
	}
	if _, ok := vertexClient.(*VertexAIClient); !ok {
		t.Fatalf("expected *VertexAIClient, got %T", vertexClient)
	}
}

func TestAgyClientGenerateAndReviseCommit(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	cmd := writeFakeAgy(t, `
printf '%s\n' "$@" > "`+argsFile+`"
printf '%s\n' '{"event":"step_update","step_update":{"step_type":"agent_response","state":"ACTIVE","text_delta":""}}'
printf '%s\n' '{"event":"step_update","step_update":{"step_type":"agent_response","state":"ACTIVE","text_delta":"feat: "}}'
printf '%s\n' '{"event":"step_update","step_update":{"step_type":"agent_response","state":"DONE","text_delta":"add agy"}}'
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":"feat: add agy\n"}}'
`)
	client, err := NewAgyClient(&config.Config{AgyCommand: cmd, CommitTimeout: 5 * time.Second}, "gemini-4-carbon-low")
	if err != nil {
		t.Fatal(err)
	}

	var updates []string
	msg, err := client.GenerateCommitMessage(context.Background(), CommitInput{
		Diff:     "+hello",
		DiffStat: "a.go | 1 +",
		Language: "english",
		OnProgress: func(text string) {
			updates = append(updates, text)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg != "feat: add agy" {
		t.Fatalf("unexpected commit message: %q", msg)
	}
	wantUpdates := []string{"", "feat: ", "feat: add agy"}
	if !reflect.DeepEqual(updates, wantUpdates) {
		t.Fatalf("updates = %q, want %q", updates, wantUpdates)
	}
	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	argsText := string(rawArgs)
	for _, want := range []string{"--disable-slash-commands", "--output-format\nstream-json", "--model\ngemini-4-carbon-low", "--print=Do not call any tools"} {
		if !strings.Contains(argsText, want) {
			t.Fatalf("args missing %q:\n%s", want, argsText)
		}
	}

	if _, err := client.ReviseCommitMessage(context.Background(), CommitInput{}, "", "fix"); err == nil {
		t.Fatal("expected error for empty previous message")
	}
	if _, err := client.ReviseCommitMessage(context.Background(), CommitInput{}, "feat: x", " "); err == nil {
		t.Fatal("expected error for empty revision instructions")
	}
	msg, err = client.ReviseCommitMessage(context.Background(), CommitInput{Diff: "+hello", Language: "english"}, "feat: old", "make it shorter")
	if err != nil || msg != "feat: add agy" {
		t.Fatalf("revise commit: msg=%q err=%v", msg, err)
	}
	rawArgs, _ = os.ReadFile(argsFile)
	if !strings.Contains(string(rawArgs), "feat: old") || !strings.Contains(string(rawArgs), "make it shorter") {
		t.Fatalf("revision prompt missing inputs:\n%s", string(rawArgs))
	}
}

func TestAgyClientPullRequestStructuredAndFallback(t *testing.T) {
	structuredCmd := writeFakeAgy(t, `printf '%s\n' '{"status":"SUCCESS","response":"ignored","structured_output":{"title":"feat: add agy","body":"Body text"}}'`)
	client, err := NewAgyClient(&config.Config{AgyCommand: structuredCmd}, "gemini-4-neon-medium")
	if err != nil {
		t.Fatal(err)
	}
	pr, err := client.GeneratePullRequestContent(context.Background(), PullRequestInput{BaseBranch: "main", HeadBranch: "feat", Diff: "+x", Language: "english"})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Title != "feat: add agy" || pr.Body != "Body text" {
		t.Fatalf("unexpected PR content: %+v", pr)
	}

	fallbackCmd := writeFakeAgy(t, "printf '%s\\n' '{\"status\":\"SUCCESS\",\"response\":\"```json\\n{\\\"title\\\":\\\"fix: fallback\\\",\\\"body\\\":\\\"Fallback body\\\"}\\n```\"}'")
	client, _ = NewAgyClient(&config.Config{AgyCommand: fallbackCmd}, "gemini-4-neon-medium")
	pr, err = client.RevisePullRequestContent(context.Background(), PullRequestInput{BaseBranch: "main", HeadBranch: "feat", Diff: "+x", Language: "english"}, pr, "update body")
	if err != nil {
		t.Fatal(err)
	}
	if pr.Title != "fix: fallback" || pr.Body != "Fallback body" {
		t.Fatalf("unexpected fallback PR content: %+v", pr)
	}
}

func TestAgyClientErrorsAndTimeout(t *testing.T) {
	errorJSONCmd := writeFakeAgy(t, `printf '%s\n' '{"event":"result","result":{"status":"ERROR","error":"bad model"}}'; exit 1`)
	client, _ := NewAgyClient(&config.Config{AgyCommand: errorJSONCmd, CommitTimeout: 5 * time.Second}, "bad")
	if _, err := client.GenerateCommitMessage(context.Background(), CommitInput{Diff: "+x"}); err == nil || !strings.Contains(err.Error(), "bad model") {
		t.Fatalf("expected agy error message, got: %v", err)
	}

	stderrCmd := writeFakeAgy(t, `echo "boom" >&2; exit 2`)
	client, _ = NewAgyClient(&config.Config{AgyCommand: stderrCmd, CommitTimeout: 5 * time.Second}, "bad")
	if _, err := client.GenerateCommitMessage(context.Background(), CommitInput{Diff: "+x"}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected stderr details, got: %v", err)
	}

	emptyCmd := writeFakeAgy(t, `printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":"   "}}'`)
	client, _ = NewAgyClient(&config.Config{AgyCommand: emptyCmd, CommitTimeout: 5 * time.Second}, "ok")
	if _, err := client.GenerateCommitMessage(context.Background(), CommitInput{Diff: "+x"}); err == nil || !strings.Contains(err.Error(), "empty text") {
		t.Fatalf("expected empty response error, got: %v", err)
	}

	slowCmd := writeFakeAgy(t, `sleep 5`)
	client, _ = NewAgyClient(&config.Config{AgyCommand: slowCmd, CommitTimeout: 100 * time.Millisecond}, "ok")
	if _, err := client.GenerateCommitMessage(context.Background(), CommitInput{Diff: "+x"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got: %v", err)
	}

	prErrCmd := writeFakeAgy(t, `printf '%s\n' '{"status":"ERROR","error":"pr boom"}'; exit 1`)
	client, _ = NewAgyClient(&config.Config{AgyCommand: prErrCmd}, "ok")
	if _, err := client.GeneratePullRequestContent(context.Background(), PullRequestInput{Diff: "+x"}); err == nil || !strings.Contains(err.Error(), "pr boom") {
		t.Fatalf("expected PR agy error message, got: %v", err)
	}
}
