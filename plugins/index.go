// Auto-index: listens to configured channels and saves file posts as searchable filters.

package plugins

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/Jisin0/Go-Filter-Bot/database"
	"github.com/Jisin0/Go-Filter-Bot/utils"
	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
)

// cleanNameRegex strips common file-name noise: extensions, dots, underscores, brackets, quality tags, and links.
var (
	extRegex     = regexp.MustCompile(`\.\w{2,4}$`)
	noiseRegex   = regexp.MustCompile(`(?i)[_\.\[\](){}]|(?:480p|720p|1080p|2160p|4k|HDRip|BluRay|WEB-DL|WEBRip|HEVC|x264|x265|AAC|DD5\.1|HDTV|DVDRip|PreDVD|CAMRip|hq).*`)
	usernameRx   = regexp.MustCompile(`(?i)@[a-zA-Z0-9_]+`)
	linkRx       = regexp.MustCompile(`(?i)(?:https?://\S+|t\.me/\S+|www\.\S+|@link)`)
	multiSpaceRx = regexp.MustCompile(`\s{2,}`)
)

// cleanFileName turns a raw file name into a clean filter keyword.
func cleanFileName(name string) string {
	name = usernameRx.ReplaceAllString(name, "")        // remove @usernames
	name = linkRx.ReplaceAllString(name, "")            // remove links/t.me
	name = extRegex.ReplaceAllString(name, "")          // remove extension
	name = noiseRegex.ReplaceAllString(name, " ")       // remove quality tags
	name = strings.NewReplacer(".", " ", "_", " ", "-", " ").Replace(name)
	name = multiSpaceRx.ReplaceAllString(name, " ")
	name = strings.TrimSpace(name)
	return strings.ToLower(name)
}

// isIndexChannel checks whether a channel ID is in the configured index list.
func isIndexChannel(chanID int64) bool {
	s := database.GetBotSettings()
	for _, id := range s.IndexChannels {
		if id == chanID {
			return true
		}
	}
	return false
}

// AutoIndex handles channel posts and saves media as global filters.
//
//nolint:errcheck
func AutoIndex(bot *gotgbot.Bot, ctx *ext.Context) error {
	msg := ctx.ChannelPost
	if msg == nil {
		return nil
	}

	// Only index from configured channels
	if !isIndexChannel(msg.Chat.Id) {
		return nil
	}

	var (
		fileID    string
		mediaType string
		rawName   string
	)

	switch {
	case msg.Document != nil:
		fileID = msg.Document.FileId
		mediaType = "document"
		rawName = msg.Document.FileName

	case msg.Video != nil:
		fileID = msg.Video.FileId
		mediaType = "video"
		rawName = msg.Video.FileName
		if rawName == "" {
			rawName = msg.Caption
		}

	case msg.Audio != nil:
		fileID = msg.Audio.FileId
		mediaType = "audio"
		rawName = msg.Audio.Title
		if rawName == "" {
			rawName = msg.Audio.FileName
		}

	default:
		return nil // not a media post
	}

	if fileID == "" || rawName == "" {
		// Fall back to caption
		if msg.Caption != "" {
			rawName = msg.Caption
		} else {
			return nil
		}
	}

	keyword := cleanFileName(rawName)
	if len(keyword) < 2 || len(keyword) > maxKeyLength {
		// keyword too short or too long – skip
		return nil
	}

	// Skip if an identical global filter already exists
	if _, exists := DB.GetMfilter(globalNumber, keyword); exists {
		return nil
	}

	caption := ""
	if msg.Caption != "" {
		caption = msg.OriginalCaptionHTML()
	}

	f := &database.Filter{
		ID:        utils.RandString(lenUniqueID),
		ChatID:    globalNumber,
		Text:      keyword,
		Content:   caption,
		FileID:    fileID,
		MediaType: mediaType,
		Length:    len(keyword),
	}

	DB.SaveMfilter(f)

	fmt.Printf("auto-index: saved filter %q from channel %d\n", keyword, msg.Chat.Id)
	return nil
}

// IndexNow handles the /index command – manually triggers indexing of a replied message.
//
//nolint:errcheck
func IndexNow(bot *gotgbot.Bot, ctx *ext.Context) error {
	if !utils.IsAdmin(ctx.EffectiveUser.Id) {
		ctx.EffectiveMessage.Reply(bot, "⛔ Only bot admins can use this command!", &gotgbot.SendMessageOpts{})
		return nil
	}

	msg := ctx.Message
	if msg.ReplyToMessage == nil {
		msg.Reply(bot, "Reply to a media message to index it.", &gotgbot.SendMessageOpts{})
		return nil
	}

	target := msg.ReplyToMessage

	var (
		fileID    string
		mediaType string
		rawName   string
	)

	switch {
	case target.Document != nil:
		fileID = target.Document.FileId
		mediaType = "document"
		rawName = target.Document.FileName
	case target.Video != nil:
		fileID = target.Video.FileId
		mediaType = "video"
		rawName = target.Video.FileName
	case target.Audio != nil:
		fileID = target.Audio.FileId
		mediaType = "audio"
		rawName = target.Audio.Title
	default:
		msg.Reply(bot, "❌ No supported media found in the replied message.", &gotgbot.SendMessageOpts{})
		return nil
	}

	if rawName == "" {
		rawName = target.Caption
	}

	// Allow custom keyword as argument
	args := strings.SplitN(msg.Text, " ", 2)
	if len(args) >= 2 && strings.TrimSpace(args[1]) != "" {
		rawName = strings.TrimSpace(args[1])
	}

	keyword := cleanFileName(rawName)
	if keyword == "" {
		msg.Reply(bot, "❌ Could not determine a keyword. Provide one: <code>/index keyword</code>", &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}

	if _, exists := DB.GetMfilter(globalNumber, keyword); exists {
		msg.Reply(bot, fmt.Sprintf("⚠️ A global filter for <code>%s</code> already exists.", keyword), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}

	caption := ""
	if target.Caption != "" {
		caption = target.OriginalCaptionHTML()
	}

	f := &database.Filter{
		ID:        utils.RandString(lenUniqueID),
		ChatID:    globalNumber,
		Text:      keyword,
		Content:   caption,
		FileID:    fileID,
		MediaType: mediaType,
		Length:    len(keyword),
	}

	DB.SaveMfilter(f)

	msg.Reply(bot,
		fmt.Sprintf("✅ Indexed as global filter: <code>%s</code>", keyword),
		&gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML},
	)
	return nil
}

// AddIndexCmd handles the /addindex command to add a channel to auto-index
//
//nolint:errcheck
func AddIndexCmd(bot *gotgbot.Bot, ctx *ext.Context) error {
	if !utils.IsAdmin(ctx.EffectiveUser.Id) {
		ctx.EffectiveMessage.Reply(bot, "⛔ Only bot admins can use this command!", &gotgbot.SendMessageOpts{})
		return nil
	}
	args := strings.Split(ctx.Message.Text, " ")
	if len(args) < 2 {
		ctx.Message.Reply(bot, "Usage: <code>/addindex &lt;channel_id&gt;</code>", &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}

	chanID, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		ctx.Message.Reply(bot, "❌ Invalid channel ID.", &gotgbot.SendMessageOpts{})
		return nil
	}

	if err := DB.AddIndexChannel(chanID); err != nil {
		ctx.Message.Reply(bot, fmt.Sprintf("❌ Failed to add: %v", err), &gotgbot.SendMessageOpts{})
		return nil
	}
	ctx.Message.Reply(bot, fmt.Sprintf("✅ Channel <code>%d</code> added to Auto-Index list.", chanID), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
	return nil
}

// DelIndexCmd handles the /delindex command to remove a channel from auto-index
//
//nolint:errcheck
func DelIndexCmd(bot *gotgbot.Bot, ctx *ext.Context) error {
	if !utils.IsAdmin(ctx.EffectiveUser.Id) {
		ctx.EffectiveMessage.Reply(bot, "⛔ Only bot admins can use this command!", &gotgbot.SendMessageOpts{})
		return nil
	}
	args := strings.Split(ctx.Message.Text, " ")
	if len(args) < 2 {
		ctx.Message.Reply(bot, "Usage: <code>/delindex &lt;channel_id&gt;</code>", &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}

	chanID, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		ctx.Message.Reply(bot, "❌ Invalid channel ID.", &gotgbot.SendMessageOpts{})
		return nil
	}

	if err := DB.RemoveIndexChannel(chanID); err != nil {
		ctx.Message.Reply(bot, fmt.Sprintf("❌ Failed to remove: %v", err), &gotgbot.SendMessageOpts{})
		return nil
	}
	ctx.Message.Reply(bot, fmt.Sprintf("✅ Channel <code>%d</code> removed from Auto-Index list.", chanID), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
	return nil
}
