package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// DockerAPI represents a Docker daemon connection
type DockerAPI struct {
	client   *http.Client
	endpoint string
	version  string
}

// ContainerConfig holds container configuration
type ContainerConfig struct {
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Ports         map[string]string `json:"ports"`
	Environment   map[string]string `json:"environment"`
	RestartPolicy string            `json:"restart_policy"`
	SSHUsername   string            `json:"ssh_username"`
	SSHPassword   string            `json:"ssh_password"`
	SSHPrivateKey string            `json:"ssh_private_key,omitempty"`
}

// ContainerSpec represents Docker API container spec
type ContainerSpec struct {
	Image        string                 `json:"Image"`
	Env          []string               `json:"Env,omitempty"`
	ExposedPorts map[string]interface{} `json:"ExposedPorts,omitempty"`
	HostConfig   HostConfig             `json:"HostConfig"`
	WorkingDir   string                 `json:"WorkingDir,omitempty"`
	Tty          bool                   `json:"Tty"`
	OpenStdin    bool                   `json:"OpenStdin"`
}

// HostConfig represents Docker host configuration
type HostConfig struct {
	PortBindings  map[string][]PortBinding `json:"PortBindings,omitempty"`
	RestartPolicy RestartPolicy            `json:"RestartPolicy,omitempty"`
	AutoRemove    bool                     `json:"AutoRemove"`
}

// PortBinding represents port binding configuration
type PortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

// RestartPolicy represents container restart policy
type RestartPolicy struct {
	Name              string `json:"Name"`
	MaximumRetryCount int    `json:"MaximumRetryCount,omitempty"`
}

// ContainerCreateResponse represents API response for container creation
type ContainerCreateResponse struct {
	ID       string   `json:"Id"`
	Warnings []string `json:"Warnings"`
}

// ImagePullProgress represents image pull progress
type ImagePullProgress struct {
	Status         string                 `json:"status"`
	ID             string                 `json:"id,omitempty"`
	Progress       string                 `json:"progress,omitempty"`
	ProgressDetail map[string]interface{} `json:"progressDetail,omitempty"`
}

// NewDockerAPI creates a new Docker API client
func NewDockerAPI() *DockerAPI {
	return &DockerAPI{
		client: &http.Client{
			Transport: &http.Transport{
				Dial: func(network, addr string) (net.Conn, error) {
					return net.Dial("unix", "/var/run/docker.sock")
				},
			},
		},
		endpoint: "http://localhost",
		version:  "v1.41",
	}
}

// makeRequest performs HTTP request to Docker API
func (d *DockerAPI) makeRequest(method, path string, body io.Reader) (*http.Response, error) {
	url := fmt.Sprintf("%s/%s%s", d.endpoint, d.version, path)
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	return d.client.Do(req)
}

// pullImage pulls a Docker image
func (d *DockerAPI) pullImage(ctx context.Context, imageName string) error {
	path := fmt.Sprintf("/images/create?fromImage=%s", imageName)
	resp, err := d.makeRequest("POST", path, nil)
	if err != nil {
		return fmt.Errorf("failed to pull image: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("pull image failed with status: %d", resp.StatusCode)
	}

	// Process pull progress
	scanner := bufio.NewScanner(resp.Body)
	fmt.Printf("Pulling image %s...\n", imageName)

	for scanner.Scan() {
		var progress ImagePullProgress
		if err := json.Unmarshal(scanner.Bytes(), &progress); err != nil {
			continue
		}

		if progress.Status != "" && progress.ID != "" {
			fmt.Printf("%s: %s\n", progress.ID, progress.Status)
		}
	}

	fmt.Printf("Image %s pulled successfully\n", imageName)
	return scanner.Err()
}

// createContainer creates a new container
func (d *DockerAPI) createContainer(ctx context.Context, config ContainerConfig) (string, error) {
	// Build container specification
	spec := d.buildContainerSpec(config)

	specJSON, err := json.Marshal(spec)
	if err != nil {
		return "", fmt.Errorf("failed to marshal container spec: %v", err)
	}

	path := fmt.Sprintf("/containers/create?name=%s", config.Name)
	resp, err := d.makeRequest("POST", path, bytes.NewReader(specJSON))
	if err != nil {
		return "", fmt.Errorf("failed to create container: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("create container failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var createResp ContainerCreateResponse
	if err := json.NewDecoder(resp.Body).Decode(&createResp); err != nil {
		return "", fmt.Errorf("failed to decode create response: %v", err)
	}

	fmt.Printf("Container created with ID: %s\n", createResp.ID)
	return createResp.ID, nil
}

// buildContainerSpec builds container specification from config
func (d *DockerAPI) buildContainerSpec(config ContainerConfig) ContainerSpec {
	// Environment variables
	env := make([]string, 0)
	for key, value := range config.Environment {
		env = append(env, fmt.Sprintf("%s=%s", key, value))
	}

	// Add SSH credentials
	if config.SSHUsername != "" {
		env = append(env, fmt.Sprintf("SSH_USER=%s", config.SSHUsername))
	}
	if config.SSHPassword != "" {
		env = append(env, fmt.Sprintf("SSH_PASSWORD=%s", config.SSHPassword))
	}

	// Exposed ports
	exposedPorts := make(map[string]interface{})
	portBindings := make(map[string][]PortBinding)

	for containerPort, hostPort := range config.Ports {
		exposedPorts[containerPort+"/tcp"] = struct{}{}
		portBindings[containerPort+"/tcp"] = []PortBinding{
			{
				HostIP:   "0.0.0.0",
				HostPort: hostPort,
			},
		}
	}

	// Restart policy
	restartPolicy := RestartPolicy{Name: "unless-stopped"}
	if config.RestartPolicy != "" {
		restartPolicy.Name = config.RestartPolicy
	}

	return ContainerSpec{
		Image:        config.Image,
		Env:          env,
		ExposedPorts: exposedPorts,
		Tty:          true,
		OpenStdin:    true,
		HostConfig: HostConfig{
			PortBindings:  portBindings,
			RestartPolicy: restartPolicy,
			AutoRemove:    false,
		},
	}
}

// startContainer starts a container
func (d *DockerAPI) startContainer(ctx context.Context, containerID string) error {
	path := fmt.Sprintf("/containers/%s/start", containerID)
	resp, err := d.makeRequest("POST", path, nil)
	if err != nil {
		return fmt.Errorf("failed to start container: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("start container failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	fmt.Printf("Container %s started successfully\n", containerID)
	return nil
}

// stopContainer stops a container
func (d *DockerAPI) stopContainer(ctx context.Context, containerID string, timeout int) error {
	path := fmt.Sprintf("/containers/%s/stop?t=%d", containerID, timeout)
	resp, err := d.makeRequest("POST", path, nil)
	if err != nil {
		return fmt.Errorf("failed to stop container: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("stop container failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	fmt.Printf("Container %s stopped\n", containerID)
	return nil
}

// removeContainer removes a container
func (d *DockerAPI) removeContainer(ctx context.Context, containerID string, force bool) error {
	path := fmt.Sprintf("/containers/%s?force=%t", containerID, force)
	resp, err := d.makeRequest("DELETE", path, nil)
	if err != nil {
		return fmt.Errorf("failed to remove container: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("remove container failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	fmt.Printf("Container %s removed\n", containerID)
	return nil
}

// SSHConnection manages SSH connectivity
type SSHConnection struct {
	config ContainerConfig
	client *ssh.Client
}

// NewSSHConnection creates a new SSH connection manager
func NewSSHConnection(config ContainerConfig) *SSHConnection {
	return &SSHConnection{config: config}
}

// Connect establishes SSH connection using functional retry pattern
func (s *SSHConnection) Connect() error {
	return retry(15, time.Second, func() error {
		return s.attemptConnection()
	})
}

// attemptConnection tries to establish SSH connection
func (s *SSHConnection) attemptConnection() error {
	authMethods := s.buildAuthMethods()
	if len(authMethods) == 0 {
		return fmt.Errorf("no authentication methods available")
	}

	sshConfig := &ssh.ClientConfig{
		User:            s.config.SSHUsername,
		Auth:            authMethods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	}

	// Get SSH port from config
	sshPort := s.config.Ports["22"]
	address := fmt.Sprintf("localhost:%s", sshPort)

	// Test TCP connection first
	conn, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		return fmt.Errorf("TCP connection failed: %v", err)
	}
	conn.Close()

	// Establish SSH connection
	client, err := ssh.Dial("tcp", address, sshConfig)
	if err != nil {
		return fmt.Errorf("SSH dial failed: %v", err)
	}

	s.client = client
	fmt.Printf("SSH connection established to %s\n", address)
	return nil
}

// buildAuthMethods builds SSH authentication methods
func (s *SSHConnection) buildAuthMethods() []ssh.AuthMethod {
	var methods []ssh.AuthMethod

	// Password authentication
	if s.config.SSHPassword != "" {
		methods = append(methods, ssh.Password(s.config.SSHPassword))
	}

	// Key-based authentication
	if s.config.SSHPrivateKey != "" {
		if key, err := loadPrivateKey(s.config.SSHPrivateKey); err == nil {
			if signer, err := ssh.ParsePrivateKey(key); err == nil {
				methods = append(methods, ssh.PublicKeys(signer))
			}
		}
	}

	return methods
}

// ExecuteCommand executes a command via SSH
func (s *SSHConnection) ExecuteCommand(command string) (string, error) {
	if s.client == nil {
		return "", fmt.Errorf("SSH not connected")
	}

	session, err := s.client.NewSession()
	if err != nil {
		return "", fmt.Errorf("failed to create session: %v", err)
	}
	defer session.Close()

	output, err := session.CombinedOutput(command)
	return strings.TrimSpace(string(output)), err
}

// Close closes SSH connection
func (s *SSHConnection) Close() error {
	if s.client != nil {
		return s.client.Close()
	}
	return nil
}

// Utility functions

// retry implements exponential backoff retry
func retry(maxAttempts int, initialDelay time.Duration, fn func() error) error {
	var lastErr error

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := fn(); err == nil {
			return nil
		} else {
			lastErr = err
			if attempt < maxAttempts-1 {
				delay := initialDelay * time.Duration(1<<uint(attempt))
				if delay > 30*time.Second {
					delay = 30 * time.Second
				}
				fmt.Printf("Retry attempt %d/%d in %v: %v\n", attempt+1, maxAttempts, delay, err)
				time.Sleep(delay)
			}
		}
	}

	return fmt.Errorf("max retries exceeded: %v", lastErr)
}

// loadPrivateKey loads SSH private key from file path
func loadPrivateKey(keyPath string) ([]byte, error) {
	// Expand home directory if needed
	if strings.HasPrefix(keyPath, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		keyPath = filepath.Join(home, keyPath[2:])
	}

	return os.ReadFile(keyPath)
}

// executeCommandPipeline executes multiple commands in sequence
func executeCommandPipeline(ssh *SSHConnection, commands []string) {
	fmt.Println("\n=== Command Execution Pipeline ===")

	for i, cmd := range commands {
		fmt.Printf("\n[%d/%d] Executing: %s\n", i+1, len(commands), cmd)

		output, err := ssh.ExecuteCommand(cmd)
		if err != nil {
			fmt.Printf("❌ Error: %v\n", err)
		} else {
			fmt.Printf("✅ Output:\n%s\n", output)
		}
	}
}

// ContainerOrchestrator orchestrates the entire container lifecycle
func ContainerOrchestrator(config ContainerConfig) error {
	ctx := context.Background()
	docker := NewDockerAPI()

	// Pull image
	fmt.Println("=== Pulling Docker Image ===")
	if err := docker.pullImage(ctx, config.Image); err != nil {
		return fmt.Errorf("image pull failed: %v", err)
	}

	// Create container
	fmt.Println("\n=== Creating Container ===")
	containerID, err := docker.createContainer(ctx, config)
	if err != nil {
		return fmt.Errorf("container creation failed: %v", err)
	}

	// Start container
	fmt.Println("\n=== Starting Container ===")
	if err := docker.startContainer(ctx, containerID); err != nil {
		return fmt.Errorf("container start failed: %v", err)
	}

	// Setup cleanup
	defer func() {
		fmt.Println("\n=== Cleanup ===")
		docker.stopContainer(ctx, containerID, 10)
		docker.removeContainer(ctx, containerID, true)
	}()

	// Wait for services to start
	fmt.Println("\n=== Waiting for SSH Service ===")
	time.Sleep(8 * time.Second)

	// Connect SSH
	fmt.Println("\n=== Establishing SSH Connection ===")
	ssh := NewSSHConnection(config)
	if err := ssh.Connect(); err != nil {
		return fmt.Errorf("SSH connection failed: %v", err)
	}
	defer ssh.Close()

	// Execute test commands
	commands := []string{
		"whoami",
		"hostname",
		"pwd",
		"cat /etc/os-release | head -3",
		"df -h | head -5",
		"ps aux | head -3",
		"ls -la",
		"ip addr show | grep inet | head -3",
	}

	executeCommandPipeline(ssh, commands)

	// Show connection info
	sshPort := config.Ports["22"]
	fmt.Printf("\n=== Connection Information ===\n")
	fmt.Printf("Container ID: %s\n", containerID)
	fmt.Printf("SSH Command: ssh -p %s %s@localhost\n", sshPort, config.SSHUsername)
	fmt.Printf("Container is running. Manual cleanup required.\n")

	return nil
}

func main() {
	// Topic Docker SSH Orchestration Golang Agent
	// Configuration
	config := ContainerConfig{
		Name:  "http-api-ssh-container",
		Image: "mimontpe/ubuntu-ssh:latest",
		Ports: map[string]string{
			"22": "2223", // Container port 22 -> Host port 2223
		},
		Environment: map[string]string{
			"DEBIAN_FRONTEND": "noninteractive",
			"TZ":              "UTC",
			"LANG":            "en_US.UTF-8",
		},
		RestartPolicy: "unless-stopped",
		SSHUsername:   "myuser",
		SSHPassword:   "mypassword",
		// SSHPrivateKey: "~/.ssh/id_rsa", // Optional: use key auth instead
	}

	// Execute container orchestration
	if err := ContainerOrchestrator(config); err != nil {
		fmt.Printf("❌ Orchestration failed: %v\n", err)
		os.Exit(1)
	}
}
