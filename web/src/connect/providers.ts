// What each provider says about using its sign-in here, shown before the reader presses
// anything. Keep these in step with "Provider restrictions" in docs/operations.md.
import type { Provider } from "../types";

export const RULES: Record<Provider, { rule: string; link: string; from: string }> = {
  claude: {
    rule: "Anthropic restricts the use of Claude.ai sign-ins outside its own apps.",
    link: "https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use", from: "Anthropic's rules",
  },
  codex: {
    rule: "OpenAI describes sending your own sign-in through a gateway. It does not cover pooling several.",
    link: "https://learn.chatgpt.com/docs/enterprise/connect-to-a-gateway#sign-in-with-chatgpt-through-a-gateway", from: "OpenAI's guide",
  },
  antigravity: {
    rule: "Google does not allow Antigravity sign-ins outside its own app.",
    link: "https://antigravity.google/terms/", from: "Google's terms",
  },
  xai: {
    rule: "xAI's subscription allowance covers its own apps. API use is billed separately.",
    link: "https://docs.grok.com/x-subscription/usage-limits", from: "xAI's limits",
  },
};
