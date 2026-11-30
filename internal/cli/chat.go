// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"jazo.ai/platform/internal/chattools"
)

func newChatCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "chat", Short: "Gère l'interface de chat (Open WebUI)"}
	tool := &cobra.Command{Use: "tool", Short: "Gère les serveurs d'outils MCP de l'interface de chat"}
	tool.AddCommand(newChatToolAddCmd(), newChatToolListCmd(), newChatToolRemoveCmd())
	cmd.AddCommand(tool)
	return cmd
}

// rolloutNote explains when the change reaches Open WebUI.
const rolloutNote = "L'opérateur met à jour la configuration d'Open WebUI, qui redémarre pour l'appliquer (une à deux minutes)."

// accessText renders the groups of a tool server.
func accessText(groups []string) string {
	if slices.Contains(groups, chattools.AllUsers) {
		return "tous les utilisateurs"
	}
	return "administrateurs (" + chattools.AdminGroup + ")"
}

// checkGroups validates --groups: Open WebUI v0.13.3 only declares the
// admins or every user (ADR 0008).
func checkGroups(groups []string) error {
	if bad := chattools.UndeclarableGroups(groups); len(bad) > 0 {
		return fmt.Errorf("groupe(s) %s non pris en charge : Open WebUI v0.13.3 ne sait réserver un serveur d'outils qu'à ses administrateurs (%s) ou l'ouvrir à tous (*) de façon déclarative (ADR 0008)",
			strings.Join(bad, ","), chattools.AdminGroup)
	}
	if slices.Contains(groups, chattools.AllUsers) && len(groups) > 1 {
		return fmt.Errorf("--groups '*' ouvre le serveur à tous : ne le combinez pas avec d'autres groupes")
	}
	return nil
}

// urlError explains a refusal of chattools.CheckURL in French.
func urlError(u string, err error) error {
	why := map[error]string{
		chattools.ErrURLInvalid:   "http ou https, avec un hôte",
		chattools.ErrURLUserinfo:  "pas d'identifiants dans l'URL ; passez le jeton par --token-env",
		chattools.ErrURLQuery:     "pas de paramètres de requête ni de fragment (Open WebUI journalise les URL)",
		chattools.ErrURLLoopback:  "adresse de bouclage refusée (localhost, 127.0.0.1, ::1, 0.0.0.0)",
		chattools.ErrURLLinkLocal: "adresse lien-local ou de métadonnées cloud refusée (169.254.0.0/16, fe80::/10)",
		chattools.ErrURLPlainHTTP: "un jeton ne passe en http clair que vers un service du cluster (*.svc, *.svc.cluster.local) ; utilisez https",
	}[err]
	return fmt.Errorf("URL refusée « %s » : %s", u, why)
}

// checkPlatform validates a declaration of jazo-platform: its URL, bearer
// (the operator's token) and the admins only.
func checkPlatform(s chattools.Server) error {
	switch {
	case s.URL != chattools.PlatformURL:
		return fmt.Errorf("%s ne se déclare qu'avec son URL %s : omettez --url", chattools.PlatformName, chattools.PlatformURL)
	case s.Auth != chattools.AuthBearer:
		return fmt.Errorf("%s utilise le jeton de l'opérateur : omettez --auth", chattools.PlatformName)
	case slices.ContainsFunc(s.Groups, func(g string) bool { return g != chattools.AdminGroup }):
		return fmt.Errorf("%s est réservé aux administrateurs (%s) : il expose l'état de tous les locataires", chattools.PlatformName, chattools.AdminGroup)
	}
	return nil
}

// checkUserCredential refuses --auth session to a host outside the cluster
// without --allow-external-session (then recorded in the declaration, which
// the operator checks again), and returns the French warning to print when a
// credential of the users (session or oauth) leaves the cluster.
func checkUserCredential(s *chattools.Server, allowExternalSession bool) (string, error) {
	if allowExternalSession && s.Auth != chattools.AuthSession {
		return "", errors.New("--allow-external-session ne s'utilise qu'avec --auth session")
	}
	if !chattools.ForwardsUserCredential(*s) {
		return "", nil
	}
	switch s.Auth {
	case chattools.AuthSession:
		if !allowExternalSession {
			return "", fmt.Errorf("--auth session refusé vers « %s », hors du cluster : le serveur recevrait le jeton de session Open WebUI de chaque utilisateur, qui permet d'agir en son nom dans l'interface de chat (pour un administrateur : lire la clé du chat et les jetons des outils, modifier les connexions). Réservez ce mode à un service du cluster (*.svc, *.svc.cluster.local), ou confirmez avec --allow-external-session pour un serveur de confiance", s.URL)
		}
		s.AllowExternalSession = true
		return fmt.Sprintf("Avertissement : %s est hors du cluster et recevra le jeton de session Open WebUI de chaque utilisateur qui appelle ses outils, administrateurs compris : il pourra agir en leur nom dans l'interface de chat, lire la clé du chat et les jetons des outils et modifier les connexions. Ne le faites que pour un serveur de confiance.", s.URL), nil
	default:
		return fmt.Sprintf("Avertissement : %s est hors du cluster et recevra le jeton d'accès Keycloak (realm jazo) de chaque utilisateur qui appelle ses outils, administrateurs compris : il pourra agir en leur nom, jusqu'à l'expiration du jeton, auprès de tout service qui accepte ce jeton. Ne le faites que pour un serveur de confiance.", s.URL), nil
	}
}

func newChatToolAddCmd() *cobra.Command {
	var name, url, auth, tokenEnv, description string
	var groups []string
	var allowExternalSession bool
	cmd := productCmd("add <nom>", "Déclare (ou remplace) un serveur d'outils MCP (Streamable HTTP)", positional("nom"),
		func(cmd *cobra.Command, args []string) error {
			s := chattools.Server{Name: args[0], URL: url, Auth: chattools.Auth(auth), Groups: groups, Description: description}
			if s.Name == chattools.PlatformName && s.URL == "" {
				// Restores the default declaration of the operator's server.
				def := chattools.Platform()
				s.URL = def.URL
				if !cmd.Flags().Changed("auth") {
					s.Auth = def.Auth
				}
				if s.Description == "" {
					s.Description = def.Description
				}
			}
			if !chattools.ValidName(s.Name) {
				return fmt.Errorf("nom de serveur d'outils invalide « %s » : minuscules, chiffres et « - », %d caractères au plus", s.Name, chattools.MaxNameLength)
			}
			if s.URL == "" {
				return errors.New("--url est obligatoire")
			}
			if !chattools.ValidAuth(s.Auth) {
				return fmt.Errorf("authentification inconnue « %s » : none, bearer, session ou oauth", auth)
			}
			if len(s.Groups) == 0 {
				s.Groups = []string{chattools.AdminGroup}
			}
			platform := s.Name == chattools.PlatformName
			if platform {
				if err := checkPlatform(s); err != nil {
					return err
				}
			} else if chattools.PointsAtPlatform(s.URL) {
				return fmt.Errorf("l'URL %s est celle du serveur de l'opérateur : déclarez-le sous le nom %s (jazo chat tool add %s)", s.URL, chattools.PlatformName, chattools.PlatformName)
			}
			if err := chattools.CheckURL(s.URL, s.Auth); err != nil {
				return urlError(s.URL, err)
			}
			if err := checkGroups(s.Groups); err != nil {
				return err
			}
			warning, err := checkUserCredential(&s, allowExternalSession)
			if err != nil {
				return err
			}
			var token []byte
			switch {
			case s.Auth != chattools.AuthBearer && tokenEnv != "":
				return fmt.Errorf("--token-env ne s'utilise qu'avec --auth bearer")
			case platform && tokenEnv != "":
				return fmt.Errorf("le jeton de %s est celui de l'opérateur : n'utilisez pas --token-env", chattools.PlatformName)
			case s.Auth == chattools.AuthBearer && !platform:
				if tokenEnv == "" {
					return errors.New("--auth bearer demande --token-env VARIABLE (le jeton est lu dans l'environnement, jamais en option)")
				}
				v, ok := os.LookupEnv(tokenEnv)
				if v = strings.TrimSpace(v); !ok || v == "" {
					return fmt.Errorf("la variable d'environnement %s est absente ou vide", tokenEnv)
				}
				token = []byte(v)
			}

			c, err := productClient(name)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			servers, err := c.ToolServers(ctx)
			if err != nil {
				return fmt.Errorf("lecture des serveurs d'outils : %w", err)
			}
			// A new token goes under a new key that nothing uses yet; the
			// declaration then switches URL and token in a single write (one
			// restart, never the new token with the old URL), and the old
			// keys of the server, unused by then, are deleted.
			if token != nil {
				if s.TokenKey, err = chattools.NewTokenKey(s.Name); err != nil {
					return err
				}
				if err := c.SetToolToken(ctx, s.TokenKey, token); err != nil {
					return fmt.Errorf("enregistrement du jeton : %w", err)
				}
			}
			replaced := false
			if i := slices.IndexFunc(servers, func(x chattools.Server) bool { return x.Name == s.Name }); i >= 0 {
				servers[i], replaced = s, true
			} else {
				servers = append(servers, s)
			}
			if err := c.SaveToolServers(ctx, servers); err != nil {
				return fmt.Errorf("enregistrement des serveurs d'outils : %w", err)
			}
			if err := c.DeleteToolTokens(ctx, s.Name, s.TokenKey); err != nil {
				return fmt.Errorf("suppression de l'ancien jeton : %w", err)
			}
			verb := "déclaré"
			if replaced {
				verb = "remplacé"
			}
			if warning != "" {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), warning)
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "Serveur d'outils %s %s : %s, authentification %s, accès : %s.\n", s.Name, verb, s.URL, s.Auth, accessText(s.Groups))
			_, _ = fmt.Fprintln(out, rolloutNote)
			return nil
		})
	addClusterFlag(cmd, &name)
	f := cmd.Flags()
	f.StringVar(&url, "url", "", "point d'accès MCP Streamable HTTP (obligatoire, sauf pour rétablir jazo-platform)")
	f.StringVar(&auth, "auth", string(chattools.AuthNone), "authentification : none, bearer (jeton partagé), session (jeton Open WebUI de l'utilisateur) ou oauth (jeton Keycloak de l'utilisateur)")
	f.StringVar(&tokenEnv, "token-env", "", "variable d'environnement qui contient le jeton (--auth bearer)")
	f.StringSliceVar(&groups, "groups", nil, "accès : platform-admins (défaut, administrateurs) ou * (tous les utilisateurs)")
	f.StringVar(&description, "description", "", "description affichée dans l'interface")
	f.BoolVar(&allowExternalSession, "allow-external-session", false, "accepte --auth session vers un hôte hors du cluster (le serveur reçoit la session Open WebUI de chaque utilisateur, administrateurs compris)")
	return cmd
}

func newChatToolListCmd() *cobra.Command {
	var name string
	cmd := productCmd("list", "Liste les serveurs d'outils MCP (sans jamais afficher les jetons)", positional(), func(cmd *cobra.Command, _ []string) error {
		c, err := productClient(name)
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		servers, err := c.ToolServers(ctx)
		if err != nil {
			return fmt.Errorf("lecture des serveurs d'outils : %w", err)
		}
		out := cmd.OutOrStdout()
		if len(servers) == 0 {
			_, _ = fmt.Fprintln(out, "Aucun serveur d'outils déclaré.")
			return nil
		}
		tokens, err := c.ToolTokens(ctx)
		if err != nil {
			return fmt.Errorf("lecture des jetons : %w", err)
		}
		t := newTable(out, "NOM", "URL", "AUTH", "JETON", "ACCÈS")
		for _, s := range servers {
			tok := "-"
			if s.Auth == chattools.AuthBearer {
				key := s.TokenKey
				if key == "" {
					key = s.Name
				}
				set := chattools.OwnsTokenKey(s.Name, key) && tokens[key]
				if s.Name == chattools.PlatformName {
					if set, err = c.PlatformTokenSet(ctx); err != nil {
						return fmt.Errorf("lecture du jeton de l'opérateur : %w", err)
					}
				}
				tok = "absent"
				if set {
					tok = "défini"
				}
			}
			t.row(s.Name, s.URL, string(s.Auth), tok, accessText(s.Groups))
		}
		t.flush()
		return nil
	})
	addClusterFlag(cmd, &name)
	return cmd
}

func newChatToolRemoveCmd() *cobra.Command {
	var name string
	cmd := productCmd("remove <nom>", "Retire un serveur d'outils MCP et son jeton", positional("nom"), func(cmd *cobra.Command, args []string) error {
		tool := args[0]
		c, err := productClient(name)
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		servers, err := c.ToolServers(ctx)
		if err != nil {
			return fmt.Errorf("lecture des serveurs d'outils : %w", err)
		}
		i := slices.IndexFunc(servers, func(x chattools.Server) bool { return x.Name == tool })
		if i < 0 {
			return fmt.Errorf("serveur d'outils inconnu : %s", tool)
		}
		// Declaration first: the token is no longer used when it goes.
		if err := c.SaveToolServers(ctx, slices.Delete(servers, i, i+1)); err != nil {
			return fmt.Errorf("enregistrement des serveurs d'outils : %w", err)
		}
		if err := c.DeleteToolTokens(ctx, tool, ""); err != nil {
			return fmt.Errorf("suppression du jeton : %w", err)
		}
		out := cmd.OutOrStdout()
		_, _ = fmt.Fprintf(out, "Serveur d'outils %s retiré.\n", tool)
		if tool == chattools.PlatformName {
			_, _ = fmt.Fprintf(out, "Pour le rétablir : jazo chat tool add %s\n", chattools.PlatformName)
		}
		_, _ = fmt.Fprintln(out, rolloutNote)
		return nil
	})
	addClusterFlag(cmd, &name)
	return cmd
}
