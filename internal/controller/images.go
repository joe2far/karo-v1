package controller

import "os"

// Image references the operator stamps onto resources it creates (agent pods,
// channel-gateway Deployments, loop-trigger CronJobs). All are overridable via
// environment variables on the operator deployment so the Helm chart can drive
// them from values.yaml without rebuilding the operator. The defaults track
// the images this repo's CI publishes under ghcr.io/joe2far.
const (
	envAgentRuntimeMCPImage   = "KARO_AGENT_RUNTIME_MCP_IMAGE"
	envChannelGatewayImage    = "KARO_CHANNEL_GATEWAY_IMAGE"
	envLoopTriggerImage       = "KARO_LOOP_TRIGGER_IMAGE"
	defaultAgentRuntimeMCPImg = "ghcr.io/joe2far/karo-agent-runtime-mcp:0.4.0-alpha"
	defaultChannelGatewayImg  = "ghcr.io/joe2far/karo-channel-gateway:0.4.0-alpha"
	defaultLoopTriggerImg     = "ghcr.io/joe2far/karo-loop-trigger:0.4.0-alpha"
)

// AgentRuntimeMCPImage returns the image to use for the per-pod
// agent-runtime-mcp sidecar container.
func AgentRuntimeMCPImage() string {
	if v := os.Getenv(envAgentRuntimeMCPImage); v != "" {
		return v
	}
	return defaultAgentRuntimeMCPImg
}

// ChannelGatewayImage returns the image to use for the per-AgentChannel
// gateway Deployment.
func ChannelGatewayImage() string {
	if v := os.Getenv(envChannelGatewayImage); v != "" {
		return v
	}
	return defaultChannelGatewayImg
}

// LoopTriggerImage returns the image to use for the AgentLoop cron-trigger
// CronJob.
func LoopTriggerImage() string {
	if v := os.Getenv(envLoopTriggerImage); v != "" {
		return v
	}
	return defaultLoopTriggerImg
}
