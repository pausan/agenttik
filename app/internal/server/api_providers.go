package server

import (
	"encoding/json"
	"os/exec"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/agent/apiprovider"
	"github.com/pausan/agenttik/app/internal/store"
)

type providerInfo struct {
	Kind           string                  `json:"kind"`
	API            *apiprovider.Connection `json:"api,omitempty"`
	CLI            string                  `json:"cli,omitempty"`
	CLIInstalled   bool                    `json:"cli_installed"`
	CLIRequirement string                  `json:"cli_requirement,omitempty"`
	InstallURL     string                  `json:"install_url,omitempty"`
	DirectLogin    bool                    `json:"direct_login"`
	Name           string                  `json:"name"`
	DisplayName    string                  `json:"display_name"`
	Models         []agent.Model           `json:"models"`
	Efforts        []string                `json:"efforts"`
	Available      bool                    `json:"available"`
	Reason         string                  `json:"reason,omitempty"`

	// Accounts are the subscriptions this provider can run under, the CLI's
	// own login first and always present. MultiAccount says whether a second
	// one can be added at all. See 050-subscription-accounts.md.
	Accounts     []accountInfo `json:"accounts"`
	MultiAccount bool          `json:"multi_account"`
}

func (s *Server) listProviders(c *fiber.Ctx) error {
	// One read for every provider's rows, rather than one per provider: they
	// are a handful of rows and this is on the app's first paint.
	accounts, err := s.store.ListAccounts()
	if err != nil {
		return err
	}
	out := make([]providerInfo, 0, len(s.registry.All()))
	for _, p := range s.registry.All() {
		_, multi := p.(agent.MultiAccount)
		info := providerInfo{
			Kind:         "subscription",
			Name:         p.Name(),
			DisplayName:  p.DisplayName(),
			Models:       []agent.Model{},
			Efforts:      p.Efforts(),
			Available:    true,
			Accounts:     s.providerAccounts(p, accounts),
			MultiAccount: multi,
		}
		if err := p.Available(); err != nil {
			info.Available, info.Reason = false, err.Error()
		}
		connected := !multi
		for _, account := range info.Accounts {
			connected = connected || account.SignedIn
		}
		if info.Available && connected {
			info.Models = p.Models()
		}
		if api, ok := p.(*apiprovider.Provider); ok {
			connection := api.Connection()
			if !connection.Catalog && !connection.KeySet {
				continue
			}
			info.Kind, info.API = "api", &connection
			info.Accounts = []accountInfo{{ID: store.SystemAccount, Alias: "API", System: true, IsDefault: true, SignedIn: connection.Enabled}}
		}
		switch p.Name() {
		case "claude":
			info.CLI, info.CLIRequirement, info.InstallURL = "claude", "Claude Code CLI is required. Install it to use a Claude subscription; subscription credentials cannot be used directly by agenttik.", "https://code.claude.com/docs/en/setup"
		case "codex":
			info.CLI, info.CLIRequirement, info.InstallURL = "codex", "Codex CLI is required for agenttik’s supported ChatGPT subscription integration. Install it, then sign in.", "https://developers.openai.com/codex/cli"
		case "copilot":
			info.CLI, info.CLIRequirement, info.InstallURL = "copilot", "GitHub Copilot CLI is required for the supported Copilot subscription integration. Install it, then sign in.", "https://docs.github.com/en/copilot/how-tos/set-up/install-copilot-cli"
		case "opencode":
			info.CLI, info.CLIRequirement, info.InstallURL = "opencode", "OpenCode CLI is optional. Automatic uses it for new conversations when installed; choose Direct to use agenttik without it.", "https://opencode.ai/docs/"
		}
		if info.CLI != "" {
			_, err := exec.LookPath(info.CLI)
			info.CLIInstalled = err == nil
		}
		_, info.DirectLogin = p.(agent.DirectAccount)
		out = append(out, info)
	}
	return c.JSON(out)
}

// subscriptionLimits returns the signed-in CLI's own subscription allowance,
// never an estimate from token totals. There are two ways to get one:
//
//   - ask, if the CLI answers a read-only local query (Codex app-server,
//     Claude Code's own /usage). The reading is current, so it is unstamped.
//   - remember, from the mid-turn readings a CLI volunteers on its own
//     (Claude Code, on a rate_limit_event line). The newest turn that
//     reported one is served, stamped with when it was recorded so the panel
//     can say how old it is.
//
// A CLI that does both is asked first, and the remembered reading stands in
// whenever the ask fails or comes back empty — an unreachable CLI, or a report
// worded in a way the parser no longer recognises, then shows the last known
// bars instead of none. A provider that does neither has no allowance bars.
//
// Both halves answer for one subscription: the account named by ?account is
// the login the CLI is asked with, and the only one whose remembered
// readings are served. Two subscriptions of a provider have two allowances,
// and showing one against the other would be worse than showing none.
func (s *Server) subscriptionLimits(c *fiber.Ctx) error {
	name := c.Params("provider")
	provider, ok := s.registry.Get(name)
	if !ok {
		return badRequest("unknown provider %q", name)
	}
	accountID := int64(c.QueryInt("account", int(store.SystemAccount)))
	home := ""
	if accountID != store.SystemAccount {
		account, err := s.store.GetAccount(accountID)
		if err != nil {
			return err
		}
		if account.Provider != name {
			return badRequest("subscription %q does not belong to %s", account.Alias, name)
		}
		home = account.Home
		// A subscription with no login yet has no allowance of its own, and
		// must not be shown someone else's: asked about a directory nothing
		// has signed into, the Copilot CLI answers with the account in the
		// machine's vault. No bars is the honest answer until it is signed
		// in. See 050-subscription-accounts.md.
		if multi, ok := provider.(agent.MultiAccount); ok && !multi.AccountStatus(home).SignedIn {
			return c.JSON([]agent.RateLimit{})
		}
	}
	var asked []agent.RateLimit
	var askErr error
	if metered, ok := provider.(agent.Metered); ok {
		asked, askErr = metered.SubscriptionLimits(c.UserContext(), home)
		if askErr == nil && len(asked) > 0 {
			return c.JSON(asked)
		}
	}

	remembered, err := s.rememberedLimits(name, accountID)
	if err != nil {
		return err
	}
	if len(remembered) > 0 {
		return c.JSON(remembered)
	}
	if askErr != nil {
		return askErr // nothing to stand in for it, so the ask's error is the answer
	}
	return c.JSON([]agent.RateLimit{})
}

// rememberedLimits is the newest allowance a provider volunteered during a
// turn, stamped with when it was recorded.
func (s *Server) rememberedLimits(name string, accountID int64) ([]agent.RateLimit, error) {
	body, at, err := s.store.LatestRateLimits(name, accountID)
	if err != nil {
		return nil, err
	}
	limits := []agent.RateLimit{}
	if body == "" {
		return limits, nil
	}
	if err := json.Unmarshal([]byte(body), &limits); err != nil {
		// A reading we can no longer read is not worth an error: the panel
		// simply shows no bars, as it does before the first turn.
		return []agent.RateLimit{}, nil
	}
	// A window that has reset since the reading started again from nothing, so
	// its old figure says nothing about now.
	now := time.Now().Unix()
	current := func(window *agent.RateLimitWindow) *agent.RateLimitWindow {
		if window != nil && window.ResetsAt > 0 && window.ResetsAt <= now {
			return nil
		}
		return window
	}
	kept := []agent.RateLimit{}
	for _, limit := range limits {
		limit.Primary, limit.Secondary = current(limit.Primary), current(limit.Secondary)
		if limit.Primary == nil && limit.Secondary == nil {
			continue
		}
		limit.ReportedAt = at
		kept = append(kept, limit)
	}
	return kept, nil
}

func (s *Server) listStars(c *fiber.Ctx) error {
	stars, err := s.store.ListStars()
	if err != nil {
		return err
	}
	return c.JSON(stars)
}

type starBody struct {
	Provider  string `json:"provider"`
	AccountID int64  `json:"account_id"`
	Model     string `json:"model"`
	Effort    string `json:"effort"`
}

func (s *Server) addStar(c *fiber.Ctx) error {
	var b starBody
	if err := c.BodyParser(&b); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if b.Provider == "" || b.Model == "" {
		return badRequest("provider and model are required")
	}
	if err := s.store.AddStar(b.Provider, b.AccountID, b.Model, b.Effort); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Server) removeStar(c *fiber.Ctx) error {
	var b starBody
	if err := c.BodyParser(&b); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if err := s.store.RemoveStar(b.Provider, b.AccountID, b.Model, b.Effort); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Server) reorderStars(c *fiber.Ctx) error {
	var body []starBody
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	stars := make([]store.Star, len(body))
	for i, star := range body {
		stars[i] = store.Star{Provider: star.Provider, AccountID: star.AccountID,
			Model: star.Model, Effort: star.Effort}
	}
	if err := s.store.ReorderStars(stars); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Server) listModelVisibility(c *fiber.Ctx) error {
	choices, err := s.store.ListHiddenModelChoices()
	if err != nil {
		return err
	}
	return c.JSON(choices)
}

type modelVisibilityBody struct {
	Provider  string `json:"provider"`
	AccountID int64  `json:"account_id"`
	Model     string `json:"model"`
	Hidden    bool   `json:"hidden"`
}

func (s *Server) setModelVisibility(c *fiber.Ctx) error {
	var body modelVisibilityBody
	if err := c.BodyParser(&body); err != nil {
		return badRequest("invalid body: %v", err)
	}
	if body.Provider == "" {
		return badRequest("provider is required")
	}
	if err := s.store.SetModelChoiceHidden(body.Provider, body.AccountID, body.Model, body.Hidden); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}
