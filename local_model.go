package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"time"
)

// Fixed loopback endpoint and local model names. No model pull, proxy,
// redirects, provider keys, or cloud tags. A nil payload only lists models.
const localGemma = "gemma4:e4b"

func localAI(ctx context.Context, endpoint string, data obj, out any) error {
	c := exec.CommandContext(ctx, "curl", "-q", "--noproxy", "*", "-fsS", "--connect-timeout", "1", "--max-time", "20", "--max-filesize", "1048576")
	if data != nil {
		body, err := json.Marshal(data)
		if err != nil {
			return err
		}
		c.Args = append(c.Args, "-H", "Content-Type: application/json", "--data-binary", "@-")
		c.Stdin = bytes.NewReader(body)
	}
	c.Args = append(c.Args, "http://127.0.0.1:11434/api/"+endpoint)
	c.WaitDelay = time.Second
	raw, err := c.Output()
	if err != nil || json.Unmarshal(raw, out) != nil {
		return errors.New("local Ollama model unavailable or invalid response")
	}
	return nil
}
