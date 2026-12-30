// What each provider says about using its sign-in here, shown before the reader presses
// anything. Keep these in step with "Provider restrictions" in docs/operations.md. The login
// command prints the same words (cmd/conduit/rules.go), and a Go test compares the two.
import type { Provider } from "../types";

/** True for each of the four in the pinned engine: every sign-in and request uses the client
 *  ID and the names of Claude Code, Codex, Antigravity or Grok. Check again when it is updated. */
export const ENGINE = "The built-in engine identifies itself to the provider as the provider's own app.";

export const RULES: Record<Provider, { rule: string; link: string; from: string }> = {
  claude: {
    rule: "Anthropic does not permit other apps to use Claude.ai sign-ins or plan allowances, and can enforce this without notice.",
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
