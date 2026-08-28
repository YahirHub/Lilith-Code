// Package commandcode contains the provider-specific pieces required to talk
// to Command Code's native CLI API. It deliberately has no dependency on the
// parent providers package so the generic provider registry can import it.
package commandcode

const (
	ID      = "commandcode"
	Name    = "Command Code"
	BaseURL = "https://api.commandcode.ai"
	EnvKey  = "COMMANDCODE_API_KEY"

	Transport = "commandcode"
)

// ModelIDs is the offline Command Code fallback known by Lilith. A connected
// provider refreshes from /provider/v1/models; these IDs keep the provider
// usable when discovery is unavailable. Context/output limits are enriched by
// internal/models in the parent providers package.
var ModelIDs = []string{
	"claude-sonnet-5",
	"claude-sonnet-4-6",
	"claude-fable-5",
	"claude-opus-5",
	"claude-opus-4-8",
	"claude-opus-4-7",
	"claude-haiku-4-5-20251001",
	"gpt-5.6-sol",
	"gpt-5.6-terra",
	"gpt-5.6-luna",
	"gpt-5.5",
	"gpt-5.4",
	"gpt-5.3-codex",
	"gpt-5.4-mini",
	"deepseek/deepseek-v4-pro",
	"deepseek/deepseek-v4-flash",
	"moonshotai/Kimi-K3",
	"moonshotai/Kimi-K2.7-Code",
	"moonshotai/Kimi-K2.7-Code-Highspeed",
	"moonshotai/Kimi-K2.6",
	"moonshotai/Kimi-K2.5",
	"zai-org/GLM-5.2",
	"zai-org/GLM-5.2-Fast",
	"zai-org/GLM-5.1",
	"zai-org/GLM-5",
	"MiniMaxAI/MiniMax-M3",
	"MiniMaxAI/MiniMax-M2.7",
	"MiniMaxAI/MiniMax-M2.5",
	"xiaomi/mimo-v2.5-pro",
	"xiaomi/mimo-v2.5",
	"Qwen/Qwen3.8-Max",
	"Qwen/Qwen3.7-Max",
	"Qwen/Qwen3.7-Plus",
	"Qwen/Qwen3.7-Flash",
	"Qwen/Qwen3.6-Max-Preview",
	"Qwen/Qwen3.6-Plus",
	"stepfun/Step-3.7-Flash",
	"stepfun/Step-3.5-Flash",
	"tencent/hy3-paid",
	"google/gemini-3.6-flash",
	"google/gemini-3.5-flash",
	"google/gemini-3.5-flash-lite",
	"google/gemini-3.1-flash-lite",
	"sakana/fugu-ultra",
	"nvidia/nemotron-3-ultra-550b-a55b",
	"thinkingmachines/inkling",
	"thinkingmachines/inkling-small",
	"poolside/laguna-s-2.1-free",
	"meta/muse-spark-1.1",
	"xai/grok-4.5",
}
