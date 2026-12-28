package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/EkeMinusYou/gelf/internal/config"
)

const agyPRSchema = `{"type":"object","required":["title","body"],"properties":{"title":{"type":"string"},"body":{"type":"string"}}}`

type AgyClient struct {
	command       string
	model         string
	commitTimeout time.Duration
}

type agyStreamEvent struct {
	Event      string `json:"event"`
	StepUpdate struct {
		StepType  string `json:"step_type"`
		State     string `json:"state"`
		TextDelta string `json:"text_delta"`
	} `json:"step_update"`
	Result agyJSONResult `json:"result"`
}

type agyJSONResult struct {
	Status           string          `json:"status"`
	Response         string          `json:"response"`
	Error            string          `json:"error"`
	StructuredOutput json.RawMessage `json:"structured_output"`
}

func NewAgyClient(cfg *config.Config, model string) (*AgyClient, error) {
	command := strings.TrimSpace(cfg.AgyCommand)
	if command == "" {
		command = config.DefaultAgyCommand
	}
	if command == "" {
		return nil, fmt.Errorf("agy command must not be empty")
	}
	return &AgyClient{
		command:       command,
		model:         model,
		commitTimeout: cfg.CommitTimeout,
	}, nil
}

func agyDirectPrompt(prompt string) string {
	return "Do not call any tools, read files, or run commands. Use only the provided diff and context, and respond directly with the requested output.\n\n" + prompt
}

func (c *AgyClient) GenerateCommitMessage(ctx context.Context, input CommitInput) (string, error) {
	prompt := agyDirectPrompt(initialCommitPrompt(input))
	text, err := c.generateCommit(ctx, prompt, input.OnProgress)
	if err != nil {
		return "", fmt.Errorf("failed to generate commit message: %w", err)
	}
	return text, nil
}

func (c *AgyClient) ReviseCommitMessage(ctx context.Context, input CommitInput, previous, instructions string) (string, error) {
	basePrompt, err := reviseCommitPrompt(input, previous, instructions)
	if err != nil {
		return "", err
	}
	text, err := c.generateCommit(ctx, agyDirectPrompt(basePrompt), input.OnProgress)
	if err != nil {
		return "", fmt.Errorf("failed to revise commit message: %w", err)
	}
	return text, nil
}

func (c *AgyClient) generateCommit(parent context.Context, prompt string, onProgress func(string)) (string, error) {
	timeout := c.commitTimeout
	if timeout <= 0 {
		timeout = config.DefaultCommitTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	args := c.baseArgs("stream-json", "", prompt)
	cmd := exec.CommandContext(ctx, c.command, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("failed to create agy stdout pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("failed to start %s: %w", c.command, err)
	}

	var streamed strings.Builder
	var resultStatus, resultResponse, resultError string

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var evt agyStreamEvent
		if err := json.Unmarshal([]byte(line), &evt); err != nil {
			continue
		}
		switch evt.Event {
		case "step_update":
			if evt.StepUpdate.StepType != "agent_response" {
				continue
			}
			if evt.StepUpdate.TextDelta != "" {
				streamed.WriteString(evt.StepUpdate.TextDelta)
				if onProgress != nil {
					onProgress(streamed.String())
				}
			} else if evt.StepUpdate.State == "ACTIVE" && streamed.Len() == 0 && onProgress != nil {
				onProgress("")
			}
		case "result":
			resultStatus = evt.Result.Status
			resultResponse = evt.Result.Response
			resultError = evt.Result.Error
		}
	}
	scanErr := scanner.Err()
	waitErr := cmd.Wait()

	if errors.Is(ctx.Err(), context.DeadlineExceeded) && parent.Err() == nil {
		return "", fmt.Errorf("commit generation timed out after %s; retry or increase commit.timeout: %w", timeout, context.DeadlineExceeded)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if resultStatus == "ERROR" {
		if strings.TrimSpace(resultError) != "" {
			return "", fmt.Errorf("agy error: %s", strings.TrimSpace(resultError))
		}
		return "", fmt.Errorf("agy returned error status")
	}
	if waitErr != nil {
		if details := strings.TrimSpace(stderr.String()); details != "" {
			return "", fmt.Errorf("%s failed: %w\n%s", c.command, waitErr, details)
		}
		return "", fmt.Errorf("%s failed: %w", c.command, waitErr)
	}
	if scanErr != nil {
		return "", fmt.Errorf("failed to read agy output: %w", scanErr)
	}

	result := strings.TrimSpace(resultResponse)
	if result == "" {
		result = strings.TrimSpace(streamed.String())
	}
	if result == "" {
		return "", fmt.Errorf("empty text in AI response")
	}
	return result, nil
}

func (c *AgyClient) GeneratePullRequestContent(ctx context.Context, input PullRequestInput) (*PullRequestContent, error) {
	return c.generatePR(ctx, agyDirectPrompt(initialPRPrompt(input)))
}

func (c *AgyClient) RevisePullRequestContent(ctx context.Context, input PullRequestInput, previous *PullRequestContent, instructions string) (*PullRequestContent, error) {
	basePrompt, err := revisePRPrompt(input, previous, instructions)
	if err != nil {
		return nil, err
	}
	return c.generatePR(ctx, agyDirectPrompt(basePrompt))
}

func (c *AgyClient) generatePR(ctx context.Context, prompt string) (*PullRequestContent, error) {
	args := c.baseArgs("json", agyPRSchema, prompt)
	cmd := exec.CommandContext(ctx, c.command, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	var res agyJSONResult
	hasJSON := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &res) == nil
	if hasJSON && res.Status == "ERROR" {
		if strings.TrimSpace(res.Error) != "" {
			return nil, fmt.Errorf("failed to generate pull request content: agy error: %s", strings.TrimSpace(res.Error))
		}
		return nil, fmt.Errorf("failed to generate pull request content: agy returned error status")
	}
	if err != nil {
		if details := strings.TrimSpace(stderr.String()); details != "" {
			return nil, fmt.Errorf("failed to generate pull request content: %s failed: %w\n%s", c.command, err, details)
		}
		return nil, fmt.Errorf("failed to generate pull request content: %s failed: %w", c.command, err)
	}
	if !hasJSON {
		return nil, fmt.Errorf("failed to parse agy JSON output: %w", fmt.Errorf("unexpected output: %s", strings.TrimSpace(stdout.String())))
	}

	structured := bytes.TrimSpace(res.StructuredOutput)
	if len(structured) > 0 && string(structured) != "null" {
		return parsePRContent(string(structured))
	}
	return parsePRContent(res.Response)
}

func (c *AgyClient) baseArgs(outputFormat, jsonSchema, prompt string) []string {
	args := []string{
		"--disable-slash-commands",
		"--output-format", outputFormat,
	}
	if jsonSchema != "" {
		args = append(args, "--json-schema", jsonSchema)
	}
	if c.model != "" {
		args = append(args, "--model", c.model)
	}
	// Attach the prompt with "=" so flags are not confused with prompt text.
	args = append(args, "--print="+prompt)
	return args
}
