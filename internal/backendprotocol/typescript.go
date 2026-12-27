// Package backendprotocol negotiates the static TypeScript subprocess contract.
package backendprotocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/internal/toolkit"
)

const Version = 1

// ErrUnsupportedOperation distinguishes a missing optional capability from a
// malformed or failed request to a backend that advertised support.
var ErrUnsupportedOperation = errors.New("TypeScript backend does not support the requested operation")

type Capabilities struct {
	RuntimeABI      int      `json:"runtimeABI,omitempty"`
	ProtocolVersion int      `json:"protocolVersion"`
	Backend         string   `json:"backend"`
	BackendVersion  string   `json:"backendVersion"`
	RuntimeVersion  string   `json:"runtimeVersion"`
	NodeVersion     string   `json:"nodeVersion"`
	IRVersions      []string `json:"irVersions"`
	Operations      []string `json:"operations"`
}

func Check(root string) (Capabilities, error) {
	var response Capabilities
	if err := invoke(root, &response, "handshake"); err != nil {
		return response, err
	}
	if response.ProtocolVersion != Version || response.Backend != "typescript" || response.RuntimeABI != 0 && response.RuntimeABI != toolkit.RuntimeABI ||
		response.BackendVersion == "" || response.RuntimeVersion == "" ||
		!slices.Contains(response.IRVersions, "1.0") || !slices.Contains(response.IRVersions, "2.0") {
		return response, errors.New("incompatible TypeScript backend protocol, runtime or IR version")
	}
	major, minor, _ := parseVersion(response.NodeVersion)
	if major < 22 || major == 22 && minor < 19 {
		return response, errors.New("TypeScript backend requires Node.js 22.19 or newer")
	}
	return response, nil
}

func parseVersion(version string) (int, int, int) {
	parts := strings.Split(strings.TrimPrefix(version, "v"), ".")
	out := [3]int{}
	for i := range out {
		if i < len(parts) {
			out[i], _ = strconv.Atoi(parts[i])
		}
	}
	return out[0], out[1], out[2]
}

func Call(root, operation, project string) ([]byte, error) {
	return call(root, operation, project, "")
}

func ContractsForEnvironment(root, project, environment string) ([]byte, error) {
	if environment == "" {
		return Call(root, "contracts", project)
	}
	return call(root, "contracts-for-environment", project, environment)
}

func call(root, operation, project, environment string) ([]byte, error) {
	capabilities, err := Check(root)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(capabilities.Operations, operation) {
		return nil, ErrUnsupportedOperation
	}
	var response struct {
		ProtocolVersion int    `json:"protocolVersion"`
		Operation       string `json:"operation"`
		Payload         string `json:"payload,omitempty"`
		Error           string `json:"error,omitempty"`
	}
	args := []string{"request", operation, project}
	if environment != "" {
		args = append(args, environment)
	}
	if err := invoke(root, &response, args...); err != nil {
		return nil, err
	}
	if response.ProtocolVersion != Version || response.Operation != operation ||
		(response.Payload == "") == (response.Error == "") {
		return nil, errors.New("invalid TypeScript backend response envelope")
	}
	if response.Error != "" {
		return nil, errors.New(response.Error)
	}
	if !json.Valid([]byte(response.Payload)) {
		return nil, errors.New("invalid TypeScript backend response payload")
	}
	return []byte(response.Payload), nil
}

func invoke(root string, response any, args ...string) error {
	script := filepath.Join(root, "backends", "typescript", "src", "protocol-cli.ts")
	command := exec.Command("node", append([]string{script}, args...)...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	data, err := command.Output()
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return fmt.Errorf("TypeScript backend protocol: %s", message)
		}
		return fmt.Errorf("TypeScript backend protocol: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(response); err != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("invalid TypeScript backend protocol response")
	}
	return nil
}
