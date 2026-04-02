// cmd/manager/main.go
//
// Entrypoint for the Cost Guardian operator.
// Sets up the controller-runtime manager, registers all controllers,
// and starts the metrics server.

package main

import (
	"fmt"
	"flag"
	"os"
	"time"

	// Core controller-runtime imports
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	costguardianv1alpha1 "github.com/youruser/k8s-cost-guardian/api/v1alpha1"
	"github.com/youruser/k8s-cost-guardian/internal/controller"
	"github.com/youruser/k8s-cost-guardian/internal/reporter"
	"github.com/youruser/k8s-cost-guardian/pkg/cloud"
	// +kubebuilder:scaffold:imports
)

// Build-time variables injected via ldflags in the Dockerfile and release workflow.
// Default values are used when running locally with `make run`.
var (
	Version   = "dev"
	Commit    = "none"
	BuildDate = "unknown"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	// Register standard Kubernetes types (Deployments, Pods, etc.)
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	// Register our custom CRD types
	utilruntime.Must(costguardianv1alpha1.AddToScheme(scheme))
}

func main() {
	// ── CLI flags ──────────────────────────────────────────────────────────────
	var (
		metricsAddr          string
		probeAddr            string
		enableLeaderElection bool
		dryRun               bool
		cloudProvider        string
		reconcileInterval    time.Duration
		minObservationHours  int
	)

	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8080",
		"The address the Prometheus metric endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081",
		"The address the health probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", true,
		"Enable leader election to ensure only one active controller instance.")
	flag.BoolVar(&dryRun, "dry-run", false,
		"Audit mode: log recommended actions but do not apply any changes.")
	flag.StringVar(&cloudProvider, "cloud-provider", "aws",
		"Cloud provider for cost pricing data: aws | gcp | azure")
	flag.DurationVar(&reconcileInterval, "reconcile-interval", 5*time.Minute,
		"How often to re-evaluate WorkloadPolicies.")
	flag.IntVar(&minObservationHours, "min-observation-hours", 24,
		"Minimum hours of metrics history required before taking action.")

	versionFlag := flag.Bool("version", false, "Print version information and exit.")

	opts := zap.Options{Development: false}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	// Handle --version before anything else — no cluster connection needed.
	if *versionFlag {
		fmt.Printf("cost-guardian version %s\n  commit: %s\n  built:  %s\n", Version, Commit, BuildDate)
		os.Exit(0)
	}

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	if dryRun {
		setupLog.Info("DRY-RUN mode enabled — no changes will be applied")
	}

	// ── Cloud pricing client ───────────────────────────────────────────────────
	pricer, err := cloud.NewPricer(cloudProvider)
	if err != nil {
		setupLog.Error(err, "failed to initialize cloud pricing client",
			"provider", cloudProvider)
		os.Exit(1)
	}

	// ── controller-runtime Manager ────────────────────────────────────────────
	// The manager owns the informer cache, client, and all controller goroutines.
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme: scheme,
		Metrics: metricsserver.Options{
			BindAddress: metricsAddr,
		},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "cost-guardian.costguardian.io",
		// Resync every 10 minutes regardless of events, so we don't
		// silently drift from desired state after a metrics gap.
		SyncPeriod: durationPtr(10 * time.Minute),
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	// ── Slack reporter ────────────────────────────────────────────────────────
	// Reads the webhook URL from SLACK_WEBHOOK_URL env var (injected via Secret).
	slackReporter := reporter.NewSlackReporter(
		os.Getenv("SLACK_WEBHOOK_URL"),
		os.Getenv("SLACK_DEFAULT_CHANNEL"),
	)

	// ── Register the WorkloadPolicy controller ────────────────────────────────
	if err = (&controller.WorkloadPolicyReconciler{
		Client:              mgr.GetClient(),
		Scheme:              mgr.GetScheme(),
		Recorder:            mgr.GetEventRecorderFor("cost-guardian"),
		Pricer:              pricer,
		Reporter:            slackReporter,
		DryRun:              dryRun,
		ReconcileInterval:   reconcileInterval,
		MinObservationHours: minObservationHours,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "WorkloadPolicy")
		os.Exit(1)
	}

	// ── Health checks ─────────────────────────────────────────────────────────
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting Cost Guardian operator",
		"dry-run", dryRun,
		"cloud-provider", cloudProvider,
		"reconcile-interval", reconcileInterval,
	)

	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

func durationPtr(d time.Duration) *time.Duration {
	return &d
}
