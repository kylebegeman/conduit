package main

import "github.com/kylebegeman/conduit/internal/pool"

// providerRules is what each provider says about using its sign-in here. The dashboard shows
// the same words (RULES in web/src/connect/providers.ts), and a test keeps the two in step.
var providerRules = map[pool.Provider]struct{ text, link, from string }{
	pool.ProviderClaude: {
		"Anthropic does not permit other apps to use Claude.ai sign-ins or plan allowances, and can enforce this without notice.",
		"https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use", "Anthropic's rules",
	},
	pool.ProviderCodex: {
		"OpenAI describes sending your own sign-in through a gateway. It does not cover pooling several.",
		"https://learn.chatgpt.com/docs/enterprise/connect-to-a-gateway#sign-in-with-chatgpt-through-a-gateway", "OpenAI's guide",
	},
	pool.ProviderAntigravity: {
		"Google does not allow Antigravity sign-ins outside its own app.",
		"https://antigravity.google/terms/", "Google's terms",
	},
	pool.ProviderXAI: {
		"xAI's subscription allowance covers its own apps. API use is billed separately.",
		"https://docs.grok.com/x-subscription/usage-limits", "xAI's limits",
	},
}
