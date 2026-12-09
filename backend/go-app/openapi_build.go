package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/Masterminds/semver"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/swarm"
	dockerclient "github.com/docker/docker/client"
	shuffle "github.com/shuffle/shuffle-shared"
)

var openAPIBuildLocks sync.Map

const appImageIDLabel = "io.shuffler.app-image-id"

func openAPIBuiltImageTag(app shuffle.WorkflowApp) string {
	return fmt.Sprintf("%s:%s_%s", baseDockerName, strings.ToLower(strings.ReplaceAll(app.Name, " ", "-")), app.AppVersion)
}

func editedOpenAPIVersion(previous, current shuffle.WorkflowApp, stored, incoming []byte) (string, error) {
	normalize := func(body []byte) (map[string]interface{}, error) {
		var spec map[string]interface{}
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()
		if err := decoder.Decode(&spec); err != nil {
			return nil, err
		}
		delete(spec, "id")
		delete(spec, "editing")
		if info, ok := spec["info"].(map[string]interface{}); ok {
			delete(info, "x-shuffle-app-version")
		}
		return spec, nil
	}
	oldSpec, err := normalize(stored)
	if err != nil {
		return "", fmt.Errorf("read saved specification: %w", err)
	}
	newSpec, err := normalize(incoming)
	if err != nil {
		return "", err
	}
	if reflect.DeepEqual(oldSpec, newSpec) {
		return previous.AppVersion, nil
	}
	names := func(app shuffle.WorkflowApp) []string {
		var result []string
		for _, action := range app.Actions {
			result = append(result, action.Name)
		}
		return result
	}
	version, err := shuffle.OpenAPIAppVersion(previous.AppVersion, names(previous), names(current))
	if err != nil || version != previous.AppVersion {
		return version, err
	}
	return nextAppPatchVersion(version)
}

func nextAppPatchVersion(version string) (string, error) {
	v, err := semver.NewVersion(version)
	if err != nil || v.Patch() == math.MaxInt64 {
		return "", fmt.Errorf("cannot increment app version %q", version)
	}
	next := v.IncPatch()
	return next.String(), nil
}

func remoteOpenAPIRebuildTarget(id, encoded string) (shuffle.WorkflowApp, error) {
	target := shuffle.WorkflowApp{ID: id, AppVersion: "1.1.0"}
	if encoded == "" {
		return target, nil
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return target, fmt.Errorf("invalid remote app metadata encoding: %w", err)
	}
	if err := json.Unmarshal(data, &target); err != nil {
		return target, fmt.Errorf("invalid remote app metadata: %w", err)
	}
	if target.ID != id {
		return target, fmt.Errorf("remote app metadata does not match the requested app ID")
	}
	return target, nil
}

func lockOpenAPIBuild(id string) (func(), error) {
	value, _ := openAPIBuildLocks.LoadOrStore(id, &sync.Mutex{})
	lock := value.(*sync.Mutex)
	if !lock.TryLock() {
		return nil, fmt.Errorf("app build is already running")
	}
	if os.Getenv("SHUFFLE_MEMCACHED") == "" {
		return lock.Unlock, nil
	}
	key := "openapi-build-" + id
	claimed, err := shuffle.ClaimCacheKey(key, 3600)
	if err != nil || !claimed {
		lock.Unlock()
		return nil, fmt.Errorf("app build is already running or its shared lock is unavailable: %v", err)
	}
	return func() {
		_ = shuffle.DeleteCache(context.Background(), key)
		lock.Unlock()
	}, nil
}

type openAPIBuildError struct {
	stage string
	err   error
}

func (e *openAPIBuildError) Error() string { return e.stage + ": " + e.err.Error() }
func (e *openAPIBuildError) Unwrap() error { return e.err }

// Publication must never advertise methods from an image which failed to build.
// Runtime confirmation is separate: a queued download is not an acknowledgement.
func finishOpenAPIBuild(build, publish, updateRuntime func() error) error {
	for _, step := range []struct {
		name string
		run  func() error
	}{{"build", build}, {"publish", publish}, {"runtime", updateRuntime}} {
		if err := step.run(); err != nil {
			return &openAPIBuildError{stage: step.name, err: err}
		}
	}
	return nil
}

func confirmOpenAPIWorkerImage(ctx context.Context, client *http.Client, endpoint, image, imageID string) error {
	body, err := json.Marshal(map[string]string{"image": image, "expected_image_id": imageID})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/api/v1/download", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var acknowledgement struct {
		Success bool   `json:"success"`
		ImageID string `json:"image_id"`
		Reason  string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&acknowledgement); err != nil {
		return fmt.Errorf("Worker did not return an image acknowledgement: %w", err)
	}
	if response.StatusCode != http.StatusOK || !acknowledgement.Success {
		return fmt.Errorf("Worker image refresh failed (HTTP %d): %s", response.StatusCode, acknowledgement.Reason)
	}
	if acknowledgement.ImageID != imageID {
		return fmt.Errorf("Worker did not confirm the requested build ID; a Worker without image acknowledgement support needs updating")
	}
	return nil
}

func verifyOpenAPIBuildImages(ctx context.Context, tags []string) error {
	if len(tags) == 0 {
		return fmt.Errorf("no image tags were built")
	}
	if isKubernetesBuild() {
		// buildImage waits for the image-publishing Kaniko job to succeed.
		return nil
	}
	client, _, err := shuffle.GetDockerClient()
	if err != nil {
		return err
	}
	defer client.Close()
	imageID := ""
	for _, tag := range tags {
		image, _, err := client.ImageInspectWithRaw(ctx, tag)
		if err != nil || image.ID == "" {
			return fmt.Errorf("built image tag %s is unavailable: %v", tag, err)
		}
		if imageID != "" && image.ID != imageID {
			return fmt.Errorf("built image tags refer to different Docker images")
		}
		imageID = image.ID
	}
	return nil
}

func isKubernetesBuild() bool {
	return strings.EqualFold(os.Getenv("IS_KUBERNETES"), "true")
}

// Confirm every schedulable Swarm node before acknowledging a local image update.
// A missing Worker or an old Worker protocol is a pending rollout, not success.
func updateOpenAPIRuntime(ctx context.Context, image string) error {
	if isKubernetesBuild() {
		return fmt.Errorf("image was published to the registry; Kubernetes runtime acknowledgement is still required")
	}
	client, _, err := shuffle.GetDockerClient()
	if err != nil {
		return err
	}
	defer client.Close()
	info, err := client.Info(ctx)
	if err != nil {
		return err
	}
	if info.Swarm.LocalNodeState != swarm.LocalNodeStateActive {
		return nil // Non-Swarm actions use the freshly built local Docker image.
	}
	if !info.Swarm.ControlAvailable {
		return fmt.Errorf("runtime confirmation requires access to a Swarm manager")
	}
	built, _, err := client.ImageInspectWithRaw(ctx, image)
	if err != nil {
		return err
	}
	if _, err := shuffle.DockerImageBuildTag(image, built.ID); err != nil { // validate only, never create the alias
		return err
	}
	nodes, err := client.NodeList(ctx, types.NodeListOptions{})
	if err != nil {
		return err
	}
	tasks, err := client.TaskList(ctx, types.TaskListOptions{Filters: filters.NewArgs(
		filters.Arg("service", "shuffle-workers"), filters.Arg("desired-state", "running"),
	)})
	if err != nil {
		return err
	}
	workers := make(map[string]string)
	networkName := os.Getenv("SHUFFLE_SWARM_NETWORK_NAME")
	if networkName == "" {
		networkName = "shuffle_swarm_executions"
	}
	for _, task := range tasks {
		if task.DesiredState != swarm.TaskStateRunning || task.Status.State != swarm.TaskStateRunning {
			continue
		}
		for _, attachment := range task.NetworksAttachments {
			if attachment.Network.Spec.Name != networkName {
				continue
			}
			for _, address := range attachment.Addresses {
				ip, _, err := net.ParseCIDR(address)
				if err == nil {
					workers[task.NodeID] = "http://" + net.JoinHostPort(ip.String(), "33333")
					break
				}
			}
		}
	}
	httpClient := &http.Client{Timeout: 5*time.Minute + 15*time.Second}
	for _, node := range nodes {
		if node.Status.State != swarm.NodeStateReady || node.Spec.Availability != swarm.NodeAvailabilityActive || node.ID == info.Swarm.NodeID {
			continue
		}
		endpoint, ok := workers[node.ID]
		if !ok {
			return fmt.Errorf("new image cannot be confirmed on node %s: no running Worker", node.Description.Hostname)
		}
		if err := confirmOpenAPIWorkerImage(ctx, httpClient, endpoint, image, built.ID); err != nil {
			return fmt.Errorf("node %s: %w", node.Description.Hostname, err)
		}
	}
	services, err := client.ServiceList(ctx, types.ServiceListOptions{})
	if err != nil {
		return err
	}
	for _, service := range services {
		container := service.Spec.TaskTemplate.ContainerSpec
		if container == nil {
			continue
		}
		currentImage := strings.SplitN(container.Image, "@", 2)[0]
		tag := image[strings.LastIndex(image, ":")+1:]
		serviceName := strings.ReplaceAll(tag, ".", "-")
		if currentImage != image && service.Spec.Name != serviceName {
			continue
		}
		if container.Image != image || container.Labels[appImageIDLabel] != built.ID {
			spec := service.Spec
			container.Image = image
			if container.Labels == nil {
				container.Labels = make(map[string]string)
			}
			container.Labels[appImageIDLabel] = built.ID
			if spec.UpdateConfig == nil {
				spec.UpdateConfig = &swarm.UpdateConfig{Parallelism: 1}
			}
			spec.UpdateConfig.Order = "start-first"
			if _, err := client.ServiceUpdate(ctx, service.ID, service.Version, spec, types.ServiceUpdateOptions{}); err != nil {
				return err
			}
		}
		if err := waitOpenAPIServiceImage(ctx, client, service, image, built.ID); err != nil {
			return err
		}
	}
	return nil
}

func waitOpenAPIServiceImage(ctx context.Context, client *dockerclient.Client, service swarm.Service, image, imageID string) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		tasks, err := client.TaskList(ctx, types.TaskListOptions{Filters: filters.NewArgs(filters.Arg("service", service.ID))})
		if err != nil {
			return err
		}
		ready, wanted, outdated := uint64(0), uint64(0), false
		for _, task := range tasks {
			if task.DesiredState == swarm.TaskStateRunning {
				wanted++
			}
			if task.Status.State != swarm.TaskStateRunning {
				continue
			}
			if task.Spec.ContainerSpec == nil || task.Spec.ContainerSpec.Image != image || task.Spec.ContainerSpec.Labels[appImageIDLabel] != imageID {
				outdated = true
			} else if task.DesiredState == swarm.TaskStateRunning {
				ready++
			}
		}
		if service.Spec.Mode.Replicated != nil && service.Spec.Mode.Replicated.Replicas != nil {
			wanted = *service.Spec.Mode.Replicated.Replicas
		} else if wanted == 0 {
			wanted = 1
		}
		if !outdated && ready >= wanted {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("app service %s has not finished updating: %w", service.Spec.Name, ctx.Err())
		case <-ticker.C:
		}
	}
}
