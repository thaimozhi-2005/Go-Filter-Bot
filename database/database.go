// (c) Jisin0

package database

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Jisin0/Go-Filter-Bot/utils/config"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

var cachedSettings map[int64]*ChatSettings = make(map[int64]*ChatSettings)
var connectionCache map[int64]int64 = make(map[int64]int64) // cache users' connections.
var defaultChatSettings ChatSettings = ChatSettings{
	Stopped: []string{},
}

// ── In-memory filter result cache ─────────────────────────────────────────────

type filterCacheEntry struct {
	results []*Filter
	expiry  time.Time
}

var (
	filterCache    sync.Map
	FilterCacheTTL = 10 * time.Minute
)

func FilterCacheKey(chatID int64, fields []string) string {
	return fmt.Sprintf("%d:%s", chatID, strings.Join(fields, ","))
}

func GetCachedFilterResults(key string) ([]*Filter, bool) {
	v, ok := filterCache.Load(key)
	if !ok {
		return nil, false
	}
	e := v.(*filterCacheEntry)
	if time.Now().After(e.expiry) {
		filterCache.Delete(key)
		return nil, false
	}
	return e.results, true
}

func SetCachedFilterResults(key string, results []*Filter) {
	filterCache.Store(key, &filterCacheEntry{
		results: results,
		expiry:  time.Now().Add(FilterCacheTTL),
	})
}

// Start cache cleanup daemon
func init() {
	go func() {
		for {
			time.Sleep(15 * time.Minute)
			now := time.Now()
			filterCache.Range(func(key, value any) bool {
				if now.After(value.(*filterCacheEntry).expiry) {
					filterCache.Delete(key)
				}
				return true
			})
		}
	}()
}

// InvalidateFilterCache removes all cached entries for a given chatID.
func InvalidateFilterCache(chatID int64) {
	prefix := fmt.Sprintf("%d:", chatID)
	filterCache.Range(func(k, _ any) bool {
		if strings.HasPrefix(k.(string), prefix) {
			filterCache.Delete(k)
		}
		return true
	})
}

// ── Ban cache ──────────────────────────────────────────────────────────────────

var banCache sync.Map // map[int64]bool

// ── Data types ─────────────────────────────────────────────────────────────────

type ChatSettings struct {
	// Stopped Global Filters
	Stopped []string
}

// A filter object stored in the database
type Filter struct {
	// Unique id of the filter
	ID string `bson:"_id"`
	// Chat where the filter is in effect
	ChatID int64 `bson:"group_id"`
	// The key/text which is filtered
	Text string `bson:"text"`
	// The text content/caption saved
	Content string `bson:"content,omitempty"`
	// The id of a media saved for the filter if any
	FileID string `bson:"file,omitempty"`
	// Buttons/markup saved for a filter if any
	Markup [][]map[string]string `bson:"button,omitempty"`
	// Alerts saved for a filter if any
	Alerts []string `bson:"alert,omitempty"`
	// Length of the text according to which filters are sorted
	Length int `bson:"length"`
	// Type of media saved if any
	MediaType string `bson:"mediaType,omitempty"`
}

// A User Saved in the database.
type User struct {
	// Unique telegram id of the user.
	ID int64 `bson:"_id"`
	// ID of the chat to which the user is connected.
	ConnectedChat int64 `bson:"connected,omitempty"`
}

// BannedUser is stored in the Banned collection.
type BannedUser struct {
	ID     int64  `bson:"_id"`
	Reason string `bson:"reason,omitempty"`
}

// BotSettings stores ALL bot-wide settings in the database.
// These can be changed at runtime via /settings command.
type BotSettings struct {
	ID             string  `bson:"_id"`
	ForceSubChats  []int64 `bson:"force_sub_chats"`
	IndexChannels  []int64 `bson:"index_channels"`
	MultiFilter    bool    `bson:"multi_filter"`
	SearchAsButton bool    `bson:"search_as_button"`
	AutoDelete     int64   `bson:"auto_delete"`
	ShortenerURL   string  `bson:"shortener_url"`
	ShortenerAPI   string  `bson:"shortener_api"`
}

const globalSettingsID = "global"

// In-memory cache of bot settings.
var (
	cachedBotSettings *BotSettings
	botSettingsMu     sync.RWMutex
)

func NewDatabase() *Database {
	if config.MongodbURI == "" {
		log.Fatal("You must set your 'MONGODB_URI' environmental variable :(")
	}

	client, err := mongo.Connect(context.TODO(), options.Client().ApplyURI(config.MongodbURI))
	if err != nil {
		panic(err)
	}

	db := client.Database("Adv_Auto_Filter")

	d := &Database{
		Client:  client,
		DB:      db,
		Ucol:    db.Collection("Users"),
		Col:     db.Collection("Main"),
		Mcol:    db.Collection("Manual_Filters"),
		BanCol:  db.Collection("Banned"),
		GlobCol: db.Collection("GlobalSettings"),
	}

	// Seed defaults from env on first run
	d.SeedBotSettings()

	return d
}

// SeedBotSettings ensures there is a settings doc in the DB.
// On first run it seeds from env vars; after that it loads from DB.
func (db *Database) SeedBotSettings() {
	res := db.GlobCol.FindOne(context.TODO(), bson.D{{Key: "_id", Value: globalSettingsID}})
	if res.Err() == mongo.ErrNoDocuments {
		// First run – seed from env
		s := BotSettings{
			ID:             globalSettingsID,
			ForceSubChats:  config.ForceSubChannels,
			IndexChannels:  config.IndexChannels,
			MultiFilter:    config.MultiFilter,
			SearchAsButton: config.SearchAsButton,
			AutoDelete:     config.AutoDelete,
			ShortenerURL:   config.ShortenerURL,
			ShortenerAPI:   config.ShortenerAPI,
		}
		db.GlobCol.InsertOne(context.TODO(), s)
		botSettingsMu.Lock()
		cachedBotSettings = &s
		botSettingsMu.Unlock()
		fmt.Println("bot settings seeded from env")
	} else {
		// Already exists – load into cache
		var s BotSettings
		res.Decode(&s)
		botSettingsMu.Lock()
		cachedBotSettings = &s
		botSettingsMu.Unlock()
		fmt.Println("bot settings loaded from db")
	}
}

// GetBotSettings returns the cached bot settings.
func GetBotSettings() BotSettings {
	botSettingsMu.RLock()
	defer botSettingsMu.RUnlock()
	if cachedBotSettings == nil {
		return BotSettings{}
	}
	return *cachedBotSettings
}

// SetBotSetting updates a single setting key in the DB and refreshes cache.
func (db *Database) SetBotSetting(key string, value any) error {
	t := true
	_, err := db.GlobCol.UpdateOne(
		context.TODO(),
		bson.D{{Key: "_id", Value: globalSettingsID}},
		bson.D{{Key: "$set", Value: bson.D{{Key: key, Value: value}}}},
		&options.UpdateOptions{Upsert: &t},
	)
	if err != nil {
		fmt.Printf("db.setbotsetting: %v\n", err)
		return err
	}
	db.RefreshBotSettings()
	return nil
}

// RefreshBotSettings reloads settings from DB into cache.
func (db *Database) RefreshBotSettings() {
	res := db.GlobCol.FindOne(context.TODO(), bson.D{{Key: "_id", Value: globalSettingsID}})
	if res.Err() == nil {
		var s BotSettings
		res.Decode(&s)
		botSettingsMu.Lock()
		cachedBotSettings = &s
		botSettingsMu.Unlock()
	}
}

type Database struct {
	// Mongo Client
	Client *mongo.Client
	// Database
	DB *mongo.Database
	// Users Collection
	Ucol *mongo.Collection
	// Main Collection
	Col *mongo.Collection
	// Manual Filters Collection
	Mcol *mongo.Collection
	// Banned Users Collection
	BanCol *mongo.Collection
	// Global Settings Collection
	GlobCol *mongo.Collection
}

// ── User functions ─────────────────────────────────────────────────────────────

func (db *Database) AddUser(userid int64) error {
	var (
		filter = User{ID: userid}
	)

	res := db.Ucol.FindOne(context.TODO(), filter)
	if res.Err() == mongo.ErrNoDocuments {
		_, err := db.Ucol.InsertOne(context.TODO(), filter)
		if err != nil {
			fmt.Printf("db.adduser: %v", err)
		}
	}

	return nil
}

var statText string = `
╭ ▸ <b>Users</b> : <code>%v</code> 
├ ▸ <b>Filters</b> : <code>%v</code>
├ ▸ <b>Groups</b> : <code>%v</code>
╰ ▸ <b>Banned</b> : <code>%v</code>
`

//nolint:errcheck // meh
func (db *Database) Stats() string {
	users, _ := db.Ucol.CountDocuments(context.TODO(), bson.M{})
	chats, _ := db.Col.CountDocuments(context.TODO(), bson.M{})
	mfilters, _ := db.Mcol.CountDocuments(context.TODO(), bson.M{})
	banned, _ := db.BanCol.CountDocuments(context.TODO(), bson.M{})

	return fmt.Sprintf(statText, users, mfilters, chats, banned)
}

func (db *Database) GetConnection(userID int64) (int64, bool) {
	if c, ok := connectionCache[userID]; ok {
		if c == 0 {
			ok = false
		}

		return c, ok
	}

	res := db.Ucol.FindOne(context.TODO(), bson.D{{Key: "_id", Value: userID}})
	if res.Err() != nil { // this shouldn't happen. the user should be saved in the db.
		connectionCache[userID] = 0
		return 0, false
	}

	var doc User

	res.Decode(&doc)

	connectionCache[userID] = doc.ConnectedChat

	if doc.ConnectedChat != 0 {
		return doc.ConnectedChat, true
	}

	return doc.ConnectedChat, false
}

func (db *Database) ConnectUser(userID, chatID int64) {
	var tf = true

	_, err := db.Ucol.UpdateOne(context.TODO(), bson.D{{Key: "_id", Value: userID}}, bson.D{{Key: "$set", Value: bson.D{{Key: "connected", Value: chatID}}}}, &options.UpdateOptions{Upsert: &tf})
	if err != nil {
		fmt.Printf("db.connectuser: %v\n", err)
	}

	// clear any cache.
	delete(connectionCache, userID)
}

func (db *Database) DeleteConnection(userID int64) {
	_, err := db.Ucol.UpdateOne(context.TODO(), bson.D{{Key: "_id", Value: userID}}, bson.D{{Key: "$unset", Value: "connected"}})
	if err != nil {
		fmt.Printf("db.connectuser: %v\n", err)
	}

	// clear any cache.
	delete(connectionCache, userID)
}

// ── Ban functions ──────────────────────────────────────────────────────────────

// BanUser bans a user, preventing the bot from responding to them.
func (db *Database) BanUser(userID int64, reason string) error {
	banCache.Store(userID, true)
	t := true
	_, err := db.BanCol.UpdateOne(
		context.TODO(),
		bson.D{{Key: "_id", Value: userID}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "_id", Value: userID},
			{Key: "reason", Value: reason},
		}}},
		&options.UpdateOptions{Upsert: &t},
	)
	if err != nil {
		fmt.Printf("db.banuser: %v\n", err)
	}
	return err
}

// UnbanUser removes a ban from a user.
func (db *Database) UnbanUser(userID int64) error {
	banCache.Delete(userID)
	_, err := db.BanCol.DeleteOne(context.TODO(), bson.D{{Key: "_id", Value: userID}})
	if err != nil {
		fmt.Printf("db.unbanuser: %v\n", err)
	}
	return err
}

// IsBanned checks if a user is banned. Uses in-memory cache first.
func (db *Database) IsBanned(userID int64) bool {
	if v, ok := banCache.Load(userID); ok {
		return v.(bool)
	}
	res := db.BanCol.FindOne(context.TODO(), bson.D{{Key: "_id", Value: userID}})
	banned := res.Err() == nil
	banCache.Store(userID, banned)
	return banned
}

// GetBannedUsers returns all banned users.
func (db *Database) GetBannedUsers() ([]BannedUser, error) {
	cur, err := db.BanCol.Find(context.TODO(), bson.D{})
	if err != nil {
		return nil, err
	}
	var users []BannedUser
	if err := cur.All(context.TODO(), &users); err != nil {
		return nil, err
	}
	return users, nil
}

// ── Force-sub functions ────────────────────────────────────────────────────────

// GetForceSubChannels reads from the cached bot settings.
func (db *Database) GetForceSubChannels() []int64 {
	return GetBotSettings().ForceSubChats
}

// AddForceSubChannel adds a channel to the force-sub list and refreshes cache.
func (db *Database) AddForceSubChannel(chanID int64) error {
	t := true
	_, err := db.GlobCol.UpdateOne(
		context.TODO(),
		bson.D{{Key: "_id", Value: globalSettingsID}},
		bson.D{{Key: "$addToSet", Value: bson.D{{Key: "force_sub_chats", Value: chanID}}}},
		&options.UpdateOptions{Upsert: &t},
	)
	if err != nil && strings.Contains(err.Error(), "non-array type null") {
		_, err = db.GlobCol.UpdateOne(
			context.TODO(),
			bson.D{{Key: "_id", Value: globalSettingsID}},
			bson.D{{Key: "$set", Value: bson.D{{Key: "force_sub_chats", Value: []int64{chanID}}}}},
		)
	}
	if err == nil {
		db.RefreshBotSettings()
	}
	return err
}

// RemoveForceSubChannel removes a channel from the force-sub list and refreshes cache.
func (db *Database) RemoveForceSubChannel(chanID int64) error {
	_, err := db.GlobCol.UpdateOne(
		context.TODO(),
		bson.D{{Key: "_id", Value: globalSettingsID}},
		bson.D{{Key: "$pull", Value: bson.D{{Key: "force_sub_chats", Value: chanID}}}},
	)
	if err != nil && strings.Contains(err.Error(), "non-array type null") {
		_, err = db.GlobCol.UpdateOne(
			context.TODO(),
			bson.D{{Key: "_id", Value: globalSettingsID}},
			bson.D{{Key: "$set", Value: bson.D{{Key: "force_sub_chats", Value: []int64{}}}}},
		)
	}
	if err == nil {
		db.RefreshBotSettings()
	}
	return err
}

// ── Auto-Index functions ───────────────────────────────────────────────────────

// AddIndexChannel adds a channel to the auto-index list.
func (db *Database) AddIndexChannel(chanID int64) error {
	t := true
	_, err := db.GlobCol.UpdateOne(
		context.TODO(),
		bson.D{{Key: "_id", Value: globalSettingsID}},
		bson.D{{Key: "$addToSet", Value: bson.D{{Key: "index_channels", Value: chanID}}}},
		&options.UpdateOptions{Upsert: &t},
	)
	if err != nil && strings.Contains(err.Error(), "non-array type null") {
		_, err = db.GlobCol.UpdateOne(
			context.TODO(),
			bson.D{{Key: "_id", Value: globalSettingsID}},
			bson.D{{Key: "$set", Value: bson.D{{Key: "index_channels", Value: []int64{chanID}}}}},
		)
	}
	if err == nil {
		db.RefreshBotSettings()
	}
	return err
}

// RemoveIndexChannel removes a channel from the auto-index list.
func (db *Database) RemoveIndexChannel(chanID int64) error {
	_, err := db.GlobCol.UpdateOne(
		context.TODO(),
		bson.D{{Key: "_id", Value: globalSettingsID}},
		bson.D{{Key: "$pull", Value: bson.D{{Key: "index_channels", Value: chanID}}}},
	)
	if err != nil && strings.Contains(err.Error(), "non-array type null") {
		_, err = db.GlobCol.UpdateOne(
			context.TODO(),
			bson.D{{Key: "_id", Value: globalSettingsID}},
			bson.D{{Key: "$set", Value: bson.D{{Key: "index_channels", Value: []int64{}}}}},
		)
	}
	if err == nil {
		db.RefreshBotSettings()
	}
	return err
}

// ── Filter functions ───────────────────────────────────────────────────────────

func (db *Database) SaveMfilter(data *Filter) {
	_, err := db.Mcol.InsertOne(context.TODO(), data)
	if err != nil {
		fmt.Printf("db.savemfilter: %v\n", err)
	}
	InvalidateFilterCache(data.ChatID)
}

// Returns all manual filters for a chat.
func (db *Database) GetMfilters(chatID int64) (*mongo.Cursor, error) {
	return db.Mcol.Aggregate(
		context.TODO(),
		[]bson.D{
			{{Key: "$match", Value: bson.D{{Key: "group_id", Value: chatID}}}},
			{{Key: "$sort", Value: bson.D{{Key: "length", Value: -1}}}},
		},
	)
}

// SearchMfilterClassic uses the traditional way of fetching mfilters by fetching all mfilters of a chat and doing regex queries individually.
// This method is more resource intensive but could be faster for large scale bots with several hundred/thousand groups.
func (db *Database) SearchMfilterClassic(chatID int64, input string) (results []*Filter) {
	res, e := db.GetMfilters(chatID)
	if e != nil {
		fmt.Printf("db.searchmfiltersclassic: %v\n", e)
		return results
	}

	for res.Next(context.TODO()) {
		var f Filter

		err := res.Decode(&f)
		if err != nil {
			fmt.Printf("db.searchmfilterclassic: %v\n", err)
			continue
		}

		text := `(?i)( |^|[^\w])` + f.Text + `( |$|[^\w])`

		pattern := regexp.MustCompile(text)

		m := pattern.FindStringSubmatch(input)
		if len(m) > 0 {
			results = append(results, &f)
		}
	}

	return results
}

// SearchMfilterNew does a regex query on the database shifting some load to mongodb.
func (db *Database) SearchMfilterNew(chatID int64, fields []string, multiFilter bool) (results []*Filter) {
	pattern := "(?i).*\\b(" + strings.Join(fields, "|") + ")\\b.*"
	filter := bson.D{
		{Key: "group_id", Value: chatID},
		{Key: "text", Value: bson.M{"$regex": pattern}},
	}

	if !multiFilter {
		res := db.Mcol.FindOne(context.Background(), filter)
		switch res.Err() {
		case mongo.ErrNoDocuments:
			return results
		case nil:
			var f Filter

			if err := res.Decode(&f); err != nil {
				fmt.Printf("db.searchmfilternew: %v\n", err)
				return results
			}

			return append(results, &f)
		}
	}

	res, err := db.Mcol.Find(context.Background(), filter, options.Find().SetSort(bson.D{{Key: "length", Value: -1}}))
	if err != nil {
		fmt.Printf("db.searchmfilternew: %v\n", err)
		return results
	}

	for res.Next(context.Background()) {
		var r Filter

		err := res.Decode(&r)
		if err != nil {
			fmt.Printf("db.searchmfilternew: %v\n", err)
			continue
		}

		results = append(results, &r)
	}

	return results
}

func (db *Database) GetMfilter(chatID int64, key string) (bson.M, bool) {
	res := db.Mcol.FindOne(context.TODO(), bson.D{{Key: "group_id", Value: chatID}, {Key: "text", Value: key}})

	var b bson.M

	if res.Err() != nil {
		return b, false
	} else {
		err := res.Decode(&b)
		if err != nil {
			fmt.Printf("db.getmfilter: %v\n", err)
			return b, false
		}

		return b, true
	}
}

func (db *Database) StringMfilter(chatID int64) string {
	r, err := db.GetMfilters(chatID)
	if err != nil {
		return fmt.Sprintf("failed to get filters: %v", err)
	}

	var text string

	for r.Next(context.TODO()) {
		var d bson.M

		r.Decode(&d)
		text += fmt.Sprintf("\n• <code>%v</code>", d["text"])
	}

	return text
}

func (db *Database) StopGfilter(chatID int64, key string) {
	var t = true

	_, err := db.Col.UpdateOne(context.TODO(), bson.D{{Key: "_id", Value: chatID}}, bson.D{{Key: "$append", Value: bson.D{{Key: "stopped", Value: key}}}}, &options.UpdateOptions{Upsert: &t})
	if err != nil {
		fmt.Println(err)
	}

	go db.RecacheSettings(chatID)
}

func (db *Database) DeleteMfilter(chatID int64, key string) {
	_, err := db.Mcol.DeleteOne(context.TODO(), bson.D{{Key: "group_id", Value: chatID}, {Key: "text", Value: key}})
	if err != nil {
		fmt.Printf("db.deletemfilter: %v\n", err)
	}
	InvalidateFilterCache(chatID)
}

func (db *Database) SetChatSetting(chatID int64, key string, value any) {
	go db.SetDefaultSettings(chatID)

	_, err := db.Col.UpdateOne(context.TODO(), bson.D{{Key: "_id", Value: chatID}}, bson.D{{Key: "$set", Value: bson.D{{Key: key, Value: value}}}})
	if err != nil {
		fmt.Printf("db.connectuser: %v\n", err)
		return
	}

	go db.RecacheSettings(chatID)
}

func (db *Database) SetDefaultSettings(chatID int64) {
	r := db.Col.FindOne(context.TODO(), bson.D{{Key: "_id", Value: chatID}})
	if r.Err() == mongo.ErrNoDocuments {
		db.Col.InsertOne(context.TODO(), defaultSettings(chatID))
	}
}

func defaultSettings(chatID int64) bson.D {
	return bson.D{
		{Key: "_id", Value: chatID},
	}
}

// A Function To Update Cached Settings With Latest From DB
func (db *Database) RecacheSettings(chatID int64) {
	res := db.Col.FindOne(context.TODO(), bson.D{{Key: "_id", Value: chatID}})
	if res.Err() == mongo.ErrNoDocuments {
		cachedSettings[chatID] = &defaultChatSettings
	} else {
		var r ChatSettings

		err := res.Decode(&r)
		if err != nil {
			fmt.Printf("db.recachesettings: %v\n", err)
			return
		}

		cachedSettings[chatID] = &r
	}
}

func (db *Database) GetCachedSetting(chatID int64) *ChatSettings {
	s, e := cachedSettings[chatID]
	if !e {
		go db.RecacheSettings(chatID)
		return &defaultChatSettings
	} else {
		return s
	}
}

func (db *Database) StartGfilter(chatID int64, key string) {
	keys := db.GetCachedSetting(chatID).Stopped
	for i, k := range keys {
		if k == key {
			keys[i] = keys[len(keys)-1]
			keys = keys[:len(keys)-1]
		}
	}

	_, err := db.Col.UpdateOne(context.TODO(), bson.D{{Key: "_id", Value: chatID}}, bson.D{{Key: "$set", Value: bson.D{{Key: "stopped", Value: keys}}}})
	if err != nil {
		fmt.Printf("db.startgfilter: %v\n", err)
	}

	go db.RecacheSettings(chatID)
}

func (db *Database) GetAlert(uniqueID string, index int) string {
	defaultString := "404: Content Not Found !"
	res := db.Mcol.FindOne(context.TODO(), bson.D{{Key: "_id", Value: uniqueID}})

	var f Filter

	res.Decode(&f)

	if len(f.Alerts) < index+1 {
		return defaultString
	} else {
		return f.Alerts[index]
	}
}
