package llm_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
	tcollama "github.com/testcontainers/testcontainers-go/modules/ollama"
)

const ollamaBaseImage = "ollama/ollama:0.5.12"

func startOllama(ctx context.Context, modelName string) (*tcollama.OllamaContainer, string, error) {
	baseURL := localOllamaBaseURL()
	if isLocalOllamaReachable(baseURL) {
		if err := pullLocalModel(ctx, baseURL, modelName); err != nil {
			return nil, "", fmt.Errorf("pull model %s on local ollama: %w", modelName, err)
		}
		return nil, baseURL, nil
	}

	return startOllamaContainer(ctx, modelName)
}

func stopOllama(container *tcollama.OllamaContainer) {
	if container != nil {
		_ = testcontainers.TerminateContainer(container)
	}
}

func localOllamaBaseURL() string {
	if baseURL := os.Getenv("OLLAMA_BASE_URL"); baseURL != "" {
		return baseURL
	}
	return "http://localhost:11434"
}

func isLocalOllamaReachable(baseURL string) bool {
	httpClient := &http.Client{Timeout: 2 * time.Second}
	resp, err := httpClient.Get(baseURL + "/api/version")
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode == http.StatusOK
}

func pullLocalModel(ctx context.Context, baseURL, modelName string) error {
	body := strings.NewReader(fmt.Sprintf(`{"name":%q,"stream":false}`, modelName))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/pull", body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama pull returned status %d", resp.StatusCode)
	}
	return nil
}

func startOllamaContainer(ctx context.Context, modelName string) (*tcollama.OllamaContainer, string, error) {
	cachedImage := "llm-server-ollama-cache:" + strings.ReplaceAll(modelName, ":", "-")

	if ollamaImageExists(ctx, cachedImage) {
		return runOllama(ctx, cachedImage)
	}

	container, baseURL, err := runOllama(ctx, ollamaBaseImage)
	if err != nil {
		return nil, "", err
	}

	if _, _, err = container.Exec(ctx, []string{"ollama", "pull", modelName}); err != nil {
		_ = testcontainers.TerminateContainer(container)
		return nil, "", fmt.Errorf("pull model %s: %w", modelName, err)
	}

	_ = container.Commit(ctx, cachedImage)

	return container, baseURL, nil
}

func runOllama(ctx context.Context, image string) (*tcollama.OllamaContainer, string, error) {
	container, err := tcollama.Run(ctx, image)
	if err != nil {
		return nil, "", fmt.Errorf("start ollama container: %w", err)
	}

	baseURL, err := container.ConnectionString(ctx)
	if err != nil {
		_ = testcontainers.TerminateContainer(container)
		return nil, "", fmt.Errorf("get ollama connection string: %w", err)
	}

	return container, baseURL, nil
}

func ollamaImageExists(ctx context.Context, image string) bool {
	cli, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		return false
	}

	list, err := cli.ImageList(ctx, client.ImageListOptions{
		Filters: make(client.Filters).Add("reference", image),
	})
	return err == nil && len(list.Items) > 0
}
