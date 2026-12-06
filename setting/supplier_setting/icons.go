package supplier_setting

import (
	"slices"
	"strings"
)

// Brand identifiers from @lobehub/icons 5.22.0 es/toc.json and the custom
// icons in web/src/lib/lobe-icon.tsx. The renderer falls back to Mono when
// a known variant is unavailable for a given brand.
var iconBrands = strings.Fields(`
AMDRadeonCloud Ace Adobe AdobeFirefly AgentVoice AgnesAI Agui Ai2 Ai21 Ai302 Ai360 AiHubMix AiMass
AiStudio AionLabs AirJelly AkashChat AlephAlpha Alibaba AlibabaCloud Amp Anspire AntGroup Anthropic
Antigravity Anyscale Apertis Apple Arcee AskVerdict AssemblyAI AtlasCloud Automatic Aws Aya Azure
AzureAI BAAI Baichuan Baidu BaiduCloud Bailian Baseten Bedrock Bfl Bilibili BilibiliIndex Bing Bocha
Brave BriaAI Browserless BurnCloud ByteDance CapCut CelestoAI CentML Cerebras ChatGLM CherryStudio
Chutes Civitai Claude ClaudeCode Cline Clipdrop Cloudflare CodeBuddy CodeFlicker CodeGeeX Codex
CogVideo CogView Cohere Colab CometAPI ComfyUI CommandA CommandCode Copilot CopilotKit Coqui Coze
CrewAI Crusoe Cursor CyberCut Dalle Dbrx Decart DeepAI DeepCogito DeepInfra DeepL DeepMind DeepSeek
Devin Dify DigitalOcean Doc2X DocSearch Dolphin DotsStudio Doubao DreamMachine ElevenLabs ElevenX
EssentialAI Exa Fal FastGPT Featherless Figma Firecrawl Fireworks FishAudio Flora Flowith Flux
Friendli GLMV Gemini GeminiCLI Gemma GiteeAI Github GithubCopilot Glama Glif GmiCloud Google
GoogleCloud Goose Gradio Greptile Grok Groq Hailuo Haiper HappyHorse Hedra HermesAgent Higress
Huawei HuaweiCloud HuggingFace Hunyuan Hyperbolic IBM IFlyTekCloud Ideogram Inception Inceptron
Inference Infermatic Infinigence Inflection InternLM IoNet Jimeng Jina Junie Kagi KiloCode Kimi Kiro
Kling Kluster Kolors Krea KwaiKAT Kwaipilot LG LLaVA Lambda LangChain LangGraph LangSmith Langfuse
LeptonAI Lightricks Liquid LiveKit LlamaIndex LlmApi LmStudio LobeHub LongCat Lovable Lovart Luma
MCP Magic Make Manus Mastra McpSo Menlo Meshy Meta MetaAI MetaGPT Microsoft Midjourney Minimax
Mistral ModelScope Monica Moonshot Morph Moxt MyShell N8n NPLCloud NanoBanana Nebius NewAPI Nextbit
NotebookLM Notion NousResearch Nova NovelAI Novita Nvidia Obsidian Ollama OpenAI OpenChat OpenClaw
OpenCode OpenHands OpenHuman OpenRouter OpenWebUI PPIO PaLM Parasail Perceptron Perplexity Phala
Phidata Phind Pi Pika PixVerse Player2 Poe Pollinations Poolside PrunaAI PydanticAI Qingyan Qiniu
Qoder Qwen RSSHub Railway Recraft Reka Relace Replicate Replit Reve RooCode Runway Rwkv SGLang
Sakana SambaNova SearXNG Search1API SearchApi SenseNova SiliconCloud SillyTavern Skywork Slock
Smithery Snowflake SophNet Sora Spark SpeedAI Stability StateCloud Stepfun Straico StreamLake
Sub2API SubModel Suno Sync TII Targon Tavily Tencent TencentCloud Tiangong Together TopazLabs Trae
Tripo TuriX Udio UnionAlpha Unsloth Unstructured Upstage V0 VectorizerAI Venice Vercel VertexAI Vidu
Viggle Vllm Volcengine Voyage Wafer Wan Wandb WaveSpeed Wenxin Windsurf WorkersAI WorldRouter XAI
XiaomiMiMo Xinference Xpay Xuanyuan Yandex Yi YouMind Yuanbao ZAI Zapier Zeabur ZenMux Zencoder
ZeroOne Zhipu
`)

func isLobeIcon(name string) bool {
	brand, variant, hasVariant := strings.Cut(name, ".")
	if !slices.Contains(iconBrands, brand) {
		return false
	}
	if !hasVariant {
		return true
	}
	switch variant {
	case "Mono", "Avatar", "Brand", "BrandColor", "Color", "Combine", "Text", "TextCn", "TextColor":
		return true
	case "Simple":
		return brand == "Gemma"
	case "Morden":
		return brand == "LobeHub"
	default:
		return false
	}
}
