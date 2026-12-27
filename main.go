package main

import (
	"context"
	"flag"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/exporter"
	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/kube"
	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/metrics"
	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/setup"
	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/telemetry"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

var (
	conf               = flag.String("conf", "config.yaml", "The config path file")
	addr               = flag.String("metrics-address", ":2112", "The address to listen on for HTTP requests.")
	kubeconfig         = flag.String("kubeconfig", "", "Path to the kubeconfig file to use.")
	tlsConf            = flag.String("metrics-tls-config", "", "The TLS config file for your metrics.")
	enablePprof        = flag.Bool("enable-pprof", false, "Enable pprof profiling")
	enableBlockProfile = flag.Bool("enable-block-profile", false, "Enable block profiling")
)

func main() {
	os.Exit(run())
}

//nolint:gocyclo
func run() int {
	flag.Parse()

	log.Info().Msg("Reading config file " + *conf)
	configBytes, err := os.ReadFile(*conf)
	if err != nil {
		log.Fatal().Err(err).Msg("cannot read config file")
	}

	configBytes = []byte(os.ExpandEnv(string(configBytes)))

	cfg, err := setup.ParseConfigFromBytes(configBytes)
	if err != nil {
		log.Fatal().Msg(err.Error())
	}

	if cfg.LogLevel != "" {
		level, err := zerolog.ParseLevel(cfg.LogLevel)
		if err != nil {
			log.Fatal().Err(err).Str("level", cfg.LogLevel).Msg("Invalid log level")
		}
		log.Logger = log.Logger.Level(level)
	} else {
		log.Info().Msg("Set default log level to info. Use config.logLevel=[debug | info | warn | error] to overwrite.")
		log.Logger = log.With().Caller().Logger().Level(zerolog.InfoLevel)
	}

	switch cfg.LogFormat {
	case "json":
	// Defaults to JSON already nothing to do
	case "", "pretty":
		log.Logger = log.Logger.Output(zerolog.ConsoleWriter{
			Out:        os.Stdout,
			NoColor:    false,
			TimeFormat: time.RFC3339,
		})
	default:
		log.Fatal().Str("log_format", cfg.LogFormat).Msg("Unknown log format")
	}

	enablePprofEffective := *enablePprof
	var enablePprofFlagSet bool
	enableBlockProfile := *enableBlockProfile
	var enableBlockProfileFlagSet bool
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "enable-pprof" {
			enablePprofFlagSet = true
		}
		if f.Name == "enable-block-profile" {
			enableBlockProfileFlagSet = true
		}
	})
	if !enablePprofFlagSet {
		if v := os.Getenv("ENABLE_PPROF"); v != "" {
			if b, err := strconv.ParseBool(v); err == nil {
				enablePprofEffective = b
			} else {
				log.Warn().Str("ENABLE_PPROF", v).Msg("invalid ENABLE_PPROF value; expected boolean")
			}
		}
	}
	if !enableBlockProfileFlagSet {
		if v := os.Getenv("ENABLE_BLOCK_PROFILE"); v != "" {
			if b, err := strconv.ParseBool(v); err == nil {
				enableBlockProfile = b
			} else {
				log.Warn().Str("ENABLE_BLOCK_PROFILE", v).Msg("invalid ENABLE_BLOCK_PROFILE value; expected boolean")
			}
		}
	}

	if enablePprofEffective {
		go func() {
			// Enable block profiling
			// The parameter is the sampling rate:
			// 1 = profile every blocking event (highest accuracy, highest overhead)
			// 0 = disable block profiling
			if enableBlockProfile {
				runtime.SetBlockProfileRate(1)
			}
			log.Info().Msg("pprof profiler enabled on :6060")
			server := &http.Server{
				Addr:              ":6060",
				ReadHeaderTimeout: 5 * time.Second,
			}
			if err := server.ListenAndServe(); err != nil {
				// Do not use log.Fatal here as it would kill the whole application
				log.Error().Err(err).Msg("pprof ListenAndServe failed")
				return
			}
		}()
	}

	cfg.SetDefaults()

	log.Info().Msgf("Starting with config: %#v", cfg)

	if err := cfg.Validate(); err != nil {
		log.Fatal().Err(err).Msg("config validation failed")
	}

	shutdownTelemetry, err := initializeTracing(context.Background(), cfg.DisableTracing)
	if err != nil {
		log.Fatal().Err(err).Msg("cannot initialize OpenTelemetry")
	}
	if shutdownTelemetry != nil {
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := shutdownTelemetry(shutdownCtx); err != nil {
				log.Error().Err(err).Msg("failed to flush OpenTelemetry spans")
			}
		}()
	}

	kubecfg, err := kube.GetKubernetesConfig(*kubeconfig)
	if err != nil {
		log.Error().Err(err).Msg("cannot get kubeconfig")
		return 1
	}
	kubecfg.QPS = cfg.KubeQPS
	kubecfg.Burst = cfg.KubeBurst

	metrics.Init(*addr, *tlsConf, cfg.LogLevel)
	metricsStore := metrics.NewMetricsStore(cfg.MetricsNamePrefix)

	engine := exporter.NewEngine(&cfg, &exporter.ChannelBasedReceiverRegistry{MetricsStore: metricsStore})
	onEvent := engine.OnEvent
	if cfg.ClusterName != "" {
		onEvent = func(event *kube.EnhancedEvent) {
			// note that per code this value is not set anywhere on the kubernetes side
			// https://github.com/kubernetes/apimachinery/blob/v0.22.4/pkg/apis/meta/v1/types.go#L276
			event.ClusterName = cfg.ClusterName
			engine.OnEvent(event)
		}
	}

	eventWatcherRequired, err := kube.NewEventWatcherRequired(
		kube.WithCacheSize(cfg.CacheSize),
		kube.WithMappingCacheSize(cfg.MappingCacheSize),
		kube.WithCacheTTL(cfg.CacheTTLDuration()),
		kube.WithMaxEventAgeSeconds(cfg.MaxEventAgeSeconds),
		kube.WithMetricsStore(metricsStore),
		kube.WithOnEventHandler(onEvent),
		kube.WithNamespace(cfg.Namespace),
		kube.WithOmitLookup(cfg.OmitLookup),
	)
	if err != nil {
		log.Error().Err(err).Msg("cannot create EventWatcherRequired")
		return 1
	}

	w, err := kube.NewEventWatcher(kubecfg, eventWatcherRequired)

	if err != nil {
		log.Error().Err(err).Msg("failed to create event watcher")
		engine.Stop()
		metrics.DestroyMetricsStore(metricsStore)
		return 1
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if cfg.LeaderElection.Enabled {
		var wasLeader bool
		log.Info().Msg("leader election enabled")

		onStoppedLeading := func(ctx context.Context) {
			select {
			case <-ctx.Done():
				log.Info().Msg("Context was cancelled, stopping leader election loop")
			default:
				log.Info().Msg("Lost the leader lease, stopping leader election loop")
			}
		}

		l, err := kube.NewLeaderElector(cfg.LeaderElection.LeaderElectionID, kubecfg,
			// this method gets called when this instance becomes the leader
			func(_ context.Context) {
				wasLeader = true
				log.Info().Msg("leader election won")
				w.Start()
			},
			// this method gets called when the leader election loop is closed
			// either due to context cancellation or due to losing the leader lease
			func() {
				onStoppedLeading(ctx)
			},
			func(identity string) {
				log.Info().Msg("new leader observed: " + identity)
			},
		)
		if err != nil {
			log.Error().Err(err).Msg("create leaderelector failed")
			cancel()
			w.Stop()
			engine.Stop()
			return 1
		}

		// Run returns if either the context is canceled or client stopped holding the leader lease
		l.Run(ctx)

		// We get here either because we lost the leader lease or the context was canceled.
		// In either case we want to stop the event watcher and exit.
		// However, if we were the leader, we wait leaseDuration seconds before stopping
		// so that we don't lose events until the next leader is elected. The new leader
		// will only be elected after leaseDuration seconds.
		if wasLeader {
			log.Info().Msgf("waiting leaseDuration seconds before stopping: %s", kube.GetLeaseDuration())
			time.Sleep(kube.GetLeaseDuration())
		}
	} else {
		log.Info().Msg("leader election disabled")
		w.Start()
		<-ctx.Done()
	}

	log.Info().Msg("Received signal to exit. Stopping.")
	w.Stop()
	engine.Stop()
	return 0
}

func initializeTracing(ctx context.Context, disabled bool) (func(context.Context) error, error) {
	if disabled {
		log.Info().Msg("OpenTelemetry tracing disabled")
		return nil, nil
	}
	return telemetry.Initialize(ctx)
}
