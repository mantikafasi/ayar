// A sample Discord bot whose settings live in the dashboard.
//
// With DISCORD_TOKEN set it runs as a real bot (needs the Message Content
// intent). Without it, it reads chat lines from stdin and prints its answers,
// so you can try live setting changes with no Discord account:
//
//	AYAR_URL=http://127.0.0.1:8080 AYAR_KEY=ayk_music-bot_... go run .
//	> !ping
//	pong
//	(change the prefix to ? in the dashboard)
//	> ?ping
//	pong
package main

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/mantikafasi/ayar/ayarclient"
)

// BotSettings is the bot's settings page. The dashboard is built from these tags.
type BotSettings struct {
	Prefix      string        `ayar:"prefix" label:"Command prefix" default:"!" min_len:"1" max_len:"5" required:"true"`
	Maintenance bool          `ayar:"maintenance" label:"Maintenance mode" help:"Only answers that it is under maintenance"`
	StatusText  string        `ayar:"status_text" label:"Status text" default:"/help" max_len:"128"`
	Greeting    string        `ayar:"greeting" type:"text" label:"Reply to hello" default:"Hi {user}!" max_len:"500"`
	Cooldown    time.Duration `ayar:"cooldown" label:"Per-user cooldown" default:"2s" min:"0s" max:"1h"`

	LogChannel  string   `ayar:"log_channel" label:"Log channel ID" pattern:"^[0-9]{17,20}$" section:"moderation"`
	Automod     string   `ayar:"automod" label:"Automod level" options:"off,low,high" default:"low" section:"moderation"`
	BannedWords []string `ayar:"banned_words" label:"Banned words" max_items:"500" section:"moderation"`
}

// chat is what the bot needs from Discord, so stdin can stand in for it.
type chat interface {
	Reply(channel, text string)
	SetStatus(text string)
}

type bot struct {
	cfg      *ayarclient.Settings[BotSettings]
	chat     chat
	lastSeen map[string]time.Time
}

// handle answers one message.
func (b *bot) handle(channel, user, content string) {
	s := b.cfg.Get() // always the latest values
	lower := strings.ToLower(content)
	if s.Automod != "off" && slices.ContainsFunc(s.BannedWords, func(w string) bool { return w != "" && strings.Contains(lower, strings.ToLower(w)) }) {
		b.chat.Reply(channel, "⚠ that message has a banned word")
		return
	}
	if !strings.HasPrefix(content, s.Prefix) {
		if strings.HasPrefix(lower, "hello") {
			b.chat.Reply(channel, strings.ReplaceAll(s.Greeting, "{user}", user))
		}
		return
	}
	if s.Maintenance {
		b.chat.Reply(channel, "🔧 the bot is under maintenance")
		return
	}
	if last, ok := b.lastSeen[user]; ok && time.Since(last) < s.Cooldown {
		return
	}
	b.lastSeen[user] = time.Now()
	cmd := strings.Fields(strings.TrimPrefix(content, s.Prefix))
	if len(cmd) == 0 {
		return
	}
	switch cmd[0] {
	case "ping":
		b.chat.Reply(channel, "pong")
	case "prefix":
		if len(cmd) == 2 {
			// The bot can change its own settings; the dashboard shows it live.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := b.cfg.Client().Set(ctx, "prefix", cmd[1]); err != nil {
				b.chat.Reply(channel, "can't change the prefix: "+err.Error())
				return
			}
			b.chat.Reply(channel, "prefix is now "+cmd[1])
			return
		}
		b.chat.Reply(channel, "my prefix is "+s.Prefix)
	case "help":
		b.chat.Reply(channel, fmt.Sprintf("commands: %sping, %sprefix [new], %shelp", s.Prefix, s.Prefix, s.Prefix))
	}
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	url := os.Getenv("AYAR_URL")
	if url == "" {
		url = "http://127.0.0.1:8080"
	}
	cli, err := ayarclient.Connect(ctx, ayarclient.Options{
		URL:       url,
		Key:       os.Getenv("AYAR_KEY"),
		CacheFile: envOr("AYAR_CACHE", "settings-cache.json"),
		Instance:  envOr("AYAR_INSTANCE", "shard-0"),
		Logger:    log,
	})
	if err != nil {
		log.Error("settings", "err", err)
		os.Exit(1)
	}
	defer cli.Close()
	cfg := ayarclient.Bind[BotSettings](cli)

	select {
	case <-cli.Ready():
	case <-time.After(5 * time.Second):
		log.Warn("settings server not reachable yet, starting from cached values")
	}

	var c chat
	if token := os.Getenv("DISCORD_TOKEN"); token != "" {
		dc, err := runDiscord(token)
		if err != nil {
			log.Error("discord", "err", err)
			os.Exit(1)
		}
		defer dc.s.Close()
		c = dc
	} else {
		c = stdoutChat{}
	}
	b := &bot{cfg: cfg, chat: c, lastSeen: map[string]time.Time{}}

	c.SetStatus(cfg.Get().StatusText)
	cfg.OnChange("status_text", func(_, new any) { c.SetStatus(new.(string)) })
	cfg.OnChange("maintenance", func(_, new any) {
		if new.(bool) {
			c.SetStatus("🔧 maintenance")
		} else {
			c.SetStatus(cfg.Get().StatusText)
		}
	})
	cfg.OnChange("prefix", func(old, new any) { log.Info("prefix changed", "from", old, "to", new) })

	if dc, ok := c.(*discordChat); ok {
		dc.onMessage = b.handle
		log.Info("bot running on Discord", "prefix", cfg.Get().Prefix)
		<-ctx.Done()
		return
	}

	log.Info("stdin mode: type messages, e.g. !ping", "prefix", cfg.Get().Prefix)
	lines := make(chan string)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case l, ok := <-lines:
			if !ok {
				// Keep running after stdin closes so live changes can still be watched.
				<-ctx.Done()
				return
			}
			fmt.Println("> " + l)
			b.handle("stdin", "you", l)
		}
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type stdoutChat struct{}

func (stdoutChat) Reply(_, text string) { fmt.Println(text) }
func (stdoutChat) SetStatus(text string) {
	fmt.Println("[status: " + text + "]")
}

type discordChat struct {
	s         *discordgo.Session
	onMessage func(channel, user, content string)
}

func runDiscord(token string) (*discordChat, error) {
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, err
	}
	s.Identify.Intents = discordgo.IntentsGuildMessages | discordgo.IntentsDirectMessages | discordgo.IntentMessageContent
	dc := &discordChat{s: s}
	s.AddHandler(func(s *discordgo.Session, m *discordgo.MessageCreate) {
		if m.Author == nil || m.Author.Bot || dc.onMessage == nil {
			return
		}
		dc.onMessage(m.ChannelID, m.Author.Username, m.Content)
	})
	if err := s.Open(); err != nil {
		return nil, err
	}
	return dc, nil
}

func (d *discordChat) Reply(channel, text string) { d.s.ChannelMessageSend(channel, text) }
func (d *discordChat) SetStatus(text string)      { d.s.UpdateCustomStatus(text) }
