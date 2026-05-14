package controller

import "os"

// Image references the operator stamps onto resources it creates. Today
// the only image the operator unconditionally stamps is the per-pod
// agent-runtime-mcp sidecar. The channel-gateway Deployment is gated
// behind KARO_ENABLE_CHANNEL_GATEWAY=1; cron triggers fire in-process,
// so there is no longer a karo-loop-trigger image. ChannelGatewayImage
// stays here as a hook for the v1beta1 channel gateway work.
const (
	envAgentRuntimeMCPImage   = "KARO_AGENT_RUNTIME_MCP_IMAGE"
	envChannelGatewayImage    = "KARO_CHANNEL_GATEWAY_IMAGE"
	defaultAgentRuntimeMCPImg = "ghcr.io/joe2far/karo-agent-runtime-mcp:0.4.0-alpha"
	defaultChannelGatewayImg  = "ghcr.io/joe2far/karo-channel-gateway:0.4.0-alpha"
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
// gateway Deployment. Only consulted when KARO_ENABLE_CHANNEL_GATEWAY=1
// in the operator deployment (see cmd/main.go).
func ChannelGatewayImage() string {
	if v := os.Getenv(envChannelGatewayImage); v != "" {
		return v
	}
	return defaultChannelGatewayImg
}
