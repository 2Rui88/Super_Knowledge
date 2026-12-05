package config

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"superknowledge/internal/agent"
	"superknowledge/internal/httpapp"
	"superknowledge/internal/jobs"
	"superknowledge/internal/kb"
	"superknowledge/internal/memory"
	"superknowledge/internal/pybridge"

	"gopkg.in/yaml.v3"
)

const ProjectFile = "config/application.yaml"

//go:embed application.yaml
var defaults []byte

type Identity struct {
	Tenant           string   `yaml:"tenant"`
	Actor            string   `yaml:"actor"`
	Agent            string   `yaml:"agent"`
	AllowedLibraries []string `yaml:"allowed_libraries"`
}

type HTTP struct {
	AdminToken        string                  `yaml:"-"`
	Address           string                  `yaml:"address"`
	Token             string                  `yaml:"-"`
	ReadHeaderTimeout time.Duration           `yaml:"read_header_timeout"`
	IdleTimeout       time.Duration           `yaml:"idle_timeout"`
	ShutdownTimeout   time.Duration           `yaml:"shutdown_timeout"`
	StreamPoll        time.Duration           `yaml:"stream_poll"`
	StreamHeartbeat   time.Duration           `yaml:"stream_heartbeat"`
	ProbeTimeout      time.Duration           `yaml:"probe_timeout"`
	Browser           httpapp.BrowserSettings `yaml:"browser"`
}

type Database struct {
	URL          string        `yaml:"url"`
	SetupTimeout time.Duration `yaml:"setup_timeout"`
}

type Redis struct {
	URL              string        `yaml:"url"`
	OperationTimeout time.Duration `yaml:"operation_timeout"`
	HistoryTTL       time.Duration `yaml:"history_ttl"`
	SummaryTTL       time.Duration `yaml:"summary_ttl"`
}

type Model struct {
	Name      string         `yaml:"name"`
	BaseURL   string         `yaml:"base_url"`
	Timeout   time.Duration  `yaml:"timeout"`
	ExtraBody map[string]any `yaml:"extra_body"`
	APIKey    string         `yaml:"-"`
}

type Models struct {
	Chat      Model `yaml:"chat"`
	Embedding Model `yaml:"embedding"`
	Vision    Model `yaml:"vision"`
}

// Services names the Python helpers: the docreader parses documents, the converter turns
// legacy .doc files into DOCX. Python, Dir and Grace say how a helper is started as a
// subprocess when its service is not configured.
type Services struct {
	Python    string           `yaml:"python"`
	Dir       string           `yaml:"dir"`
	Grace     time.Duration    `yaml:"grace"`
	Docreader pybridge.Options `yaml:"docreader"`
	Converter pybridge.Options `yaml:"converter"`
}

func (s Services) Local() pybridge.Local {
	return pybridge.Local{Python: s.Python, Dir: s.Dir, Grace: s.Grace}
}

type Settings struct {
	Identity  Identity        `yaml:"identity"`
	HTTP      HTTP            `yaml:"http"`
	Database  Database        `yaml:"database"`
	Redis     Redis           `yaml:"redis"`
	Services  Services        `yaml:"services"`
	Models    Models          `yaml:"models"`
	Agent     agent.Settings  `yaml:"agent"`
	Queues    jobs.Settings   `yaml:"queues"`
	Knowledge kb.Settings     `yaml:"knowledge"`
	Memory    memory.Settings `yaml:"memory"`
}

func Defaults() (Settings, error) {
	var settings Settings
	if err := decode(defaults, &settings); err != nil {
		return Settings{}, fmt.Errorf("load built-in configuration: %w", err)
	}
	return settings, nil
}

func Load(path string) (Settings, error) {
	settings, err := Defaults()
	if err != nil {
		return Settings{}, err
	}
	if path == "" {
		path = strings.TrimSpace(os.Getenv("SK_CONFIG"))
	}
	optional := path == ""
	if optional {
		path = ProjectFile
	}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := decode(data, &settings); err != nil {
			return Settings{}, fmt.Errorf("load %s: %w", path, err)
		}
	case optional && errors.Is(err, os.ErrNotExist):
	default:
		return Settings{}, fmt.Errorf("load %s: %w", path, err)
	}
	if err := settings.loadEnvironment(); err != nil {
		return Settings{}, err
	}
	if err := settings.Validate(); err != nil {
		return Settings{}, err
	}
	return settings, nil
}

func decode(data []byte, settings *Settings) error {
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(settings); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return errors.New("the configuration file must contain one YAML document")
	}
	return nil
}

func (s *Settings) loadEnvironment() error {
	for _, field := range []struct {
		key    string
		target *string
	}{
		{"SK_TENANT", &s.Identity.Tenant}, {"SK_ACTOR", &s.Identity.Actor}, {"SK_AGENT", &s.Identity.Agent},
		{"SK_ADDR", &s.HTTP.Address}, {"SK_DATABASE_URL", &s.Database.URL}, {"SK_REDIS_URL", &s.Redis.URL},
		{"SK_QUEUE_REDIS_URL", &s.Queues.RedisURL},
		{"SK_MODEL_BASE_URL", &s.Models.Chat.BaseURL}, {"SK_EMBEDDING_BASE_URL", &s.Models.Embedding.BaseURL},
		{"SK_VISION_BASE_URL", &s.Models.Vision.BaseURL},
		{"SK_DOCREADER_URL", &s.Services.Docreader.URL}, {"SK_CONVERTER_URL", &s.Services.Converter.URL},
		{"SK_DOCREADER_PYTHON", &s.Services.Python}, {"SK_DOCREADER_DIR", &s.Services.Dir},
	} {
		if value := strings.TrimSpace(os.Getenv(field.key)); value != "" {
			*field.target = value
		}
	}
	for _, field := range []struct {
		key    string
		target *string
	}{
		{"SK_CHAT_MODEL", &s.Models.Chat.Name}, {"SK_EMBEDDING_MODEL", &s.Models.Embedding.Name},
		{"SK_MODEL_API_KEY", &s.Models.Chat.APIKey}, {"SK_EMBEDDING_API_KEY", &s.Models.Embedding.APIKey},
		{"SK_VISION_MODEL", &s.Models.Vision.Name}, {"SK_VISION_API_KEY", &s.Models.Vision.APIKey},
		{"SK_API_TOKEN", &s.HTTP.Token}, {"SK_ADMIN_TOKEN", &s.HTTP.AdminToken},
		{"SK_DOCREADER_TOKEN", &s.Services.Docreader.Token}, {"SK_CONVERTER_TOKEN", &s.Services.Converter.Token},
	} {
		if value, found := os.LookupEnv(field.key); found {
			*field.target = strings.TrimSpace(value)
		}
	}
	if s.Models.Embedding.APIKey == "" {
		s.Models.Embedding.APIKey = s.Models.Chat.APIKey
	}
	if s.Models.Embedding.BaseURL == "" {
		s.Models.Embedding.BaseURL = s.Models.Chat.BaseURL
	}
	if value := strings.TrimSpace(os.Getenv("SK_ALLOWED_LIBRARIES")); value != "" {
		s.Identity.AllowedLibraries = SplitList(value)
	}
	for _, field := range []struct {
		key    string
		target *int
	}{
		{"SK_CONTEXT_TOKENS", &s.Agent.ContextWindow}, {"SK_OUTPUT_TOKENS", &s.Agent.MaxOutput},
	} {
		if value := os.Getenv(field.key); value != "" {
			number, err := strconv.Atoi(value)
			if err != nil || number <= 0 {
				return fmt.Errorf("%s must be a positive integer", field.key)
			}
			*field.target = number
		}
	}
	return nil
}

func SplitList(value string) []string {
	var result []string
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item != "" && !slices.Contains(result, item) {
			result = append(result, item)
		}
	}
	return result
}

func (s Settings) Validate() error {
	if err := s.Queues.Validate(); err != nil {
		return err
	}
	if s.Identity.Tenant == "" || s.Identity.Actor == "" || s.Identity.Agent == "" || len(s.Identity.AllowedLibraries) == 0 {
		return errors.New("identity requires tenant, actor, agent, and at least one allowed library")
	}
	if s.Database.URL == "" || s.Redis.URL == "" {
		return errors.New("database.url and redis.url are required")
	}
	if _, _, err := net.SplitHostPort(s.HTTP.Address); err != nil {
		return fmt.Errorf("http.address: %w", err)
	}
	for _, entry := range []struct {
		name  string
		value Model
	}{{"chat", s.Models.Chat}, {"embedding", s.Models.Embedding}, {"vision", s.Models.Vision}} {
		if entry.value.Name == "" && (entry.name != "vision" || entry.value.BaseURL == "") {
			continue
		}
		u, err := url.Parse(entry.value.BaseURL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("models.%s.base_url must be an HTTP or HTTPS URL", entry.name)
		}
	}
	for _, helper := range []struct {
		name    string
		service pybridge.Options
	}{{"docreader", s.Services.Docreader}, {"converter", s.Services.Converter}} {
		if helper.service.URL == "" {
			continue
		}
		u, err := url.Parse(helper.service.URL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("services.%s.url must be an HTTP or HTTPS URL", helper.name)
		}
	}
	for _, field := range []struct {
		name  string
		value time.Duration
	}{
		{"http.read_header_timeout", s.HTTP.ReadHeaderTimeout}, {"http.idle_timeout", s.HTTP.IdleTimeout},
		{"http.shutdown_timeout", s.HTTP.ShutdownTimeout}, {"http.stream_poll", s.HTTP.StreamPoll},
		{"http.probe_timeout", s.HTTP.ProbeTimeout},
		{"http.stream_heartbeat", s.HTTP.StreamHeartbeat}, {"database.setup_timeout", s.Database.SetupTimeout},
		{"redis.operation_timeout", s.Redis.OperationTimeout}, {"models.chat.timeout", s.Models.Chat.Timeout},
		{"models.embedding.timeout", s.Models.Embedding.Timeout}, {"models.vision.timeout", s.Models.Vision.Timeout}, {"agent.tool_timeout", s.Agent.ToolTimeout},
		{"services.docreader.timeout", s.Services.Docreader.Timeout}, {"services.docreader.ready_timeout", s.Services.Docreader.ReadyTimeout},
		{"services.converter.timeout", s.Services.Converter.Timeout}, {"services.converter.ready_timeout", s.Services.Converter.ReadyTimeout},
		{"services.docreader.ready_poll", s.Services.Docreader.ReadyPoll}, {"services.converter.ready_poll", s.Services.Converter.ReadyPoll},
		{"services.grace", s.Services.Grace},
		{"knowledge.word_image_timeout", s.Knowledge.WordImageTimeout}, {"knowledge.word_parse_timeout", s.Knowledge.WordParseTimeout},
		{"knowledge.word_image_budget", s.Knowledge.WordImageBudget}, {"knowledge.word_table_timeout", s.Knowledge.WordTableTimeout},
		{"knowledge.excel_parse_timeout", s.Knowledge.ExcelParseTimeout},
		{"knowledge.seed_poll", s.Knowledge.SeedPoll},
	} {
		if field.value <= 0 {
			return fmt.Errorf("%s must be a positive duration", field.name)
		}
	}
	browser := s.HTTP.Browser
	if browser.IngestionPoll < time.Millisecond || browser.StreamPoll < time.Millisecond ||
		browser.ReconnectDelay < time.Millisecond || browser.ReconnectTries < 0 ||
		browser.PDFURLLifetime < time.Millisecond || browser.DownloadURLLife < time.Millisecond {
		return errors.New("invalid http.browser polling, reconnect or URL lifetime settings")
	}
	if s.Redis.HistoryTTL < time.Second || s.Redis.SummaryTTL < time.Second {
		return errors.New("redis TTL values must be at least one second")
	}
	if s.Agent.MaxRounds < 1 || s.Agent.ContextWindow < 1 || s.Agent.MaxOutput < 1 || s.Agent.ToolOutputBudget < 256 {
		return errors.New("invalid agent round, token or tool output limits")
	}
	k, m := s.Knowledge, s.Memory
	pdf := k.PDF
	if pdf.ChunkRunes < 1 || pdf.OverlapRunes < 0 || pdf.OverlapRunes >= pdf.ChunkRunes ||
		pdf.EmbeddingRunes < 1 || pdf.EmbeddingBatch < 1 {
		return errors.New("invalid knowledge.pdf chunking or embedding settings")
	}
	if k.DefaultLimit < 1 || k.DefaultLimit > 30 || k.Matches < 1 || k.Matches > 500 ||
		k.RecallMultiplier < 1 || k.RecallMultiplier > 500 || k.RecallLimit < 1 || k.RecallLimit > 500 ||
		k.GroupConcurrency < 1 || k.ChunkRunes < 1 || k.EmbeddingBatch < 1 || k.WordMaxImages < 1 ||
		k.WordChunkRunes < 0 || k.WordOverlapRunes < 0 || k.WordIndexRunes < 0 ||
		!inRange(k.VectorThreshold, -1, 1) || !inRange(k.MMRLambda, 0, 1) ||
		!inRange(k.RRFConstant, 0, math.MaxFloat64) || !inRange(k.VectorWeight, 0, 1) ||
		!inRange(k.KeywordWeight, 0, 1) || k.VectorWeight+k.KeywordWeight == 0 {
		return errors.New("invalid knowledge retrieval, fusion or indexing settings")
	}
	if m.RecentCount < 1 || m.HistoryTokens < 1 || m.SummaryTokens < 1 || m.SummaryInput <= m.SummaryTokens ||
		m.SummaryThreshold < 1 {
		return errors.New("invalid memory budget or summary threshold")
	}
	return nil
}

func inRange(value, min, max float64) bool { return value >= min && value <= max }
