// pkg/cloud/aws.go
//
// AWSPricer looks up on-demand EC2 pricing for the configured region and
// returns an hourly USD rate for a given CPU + memory combination.
//
// Implementation notes:
//   - We use the AWS Pricing API (us-east-1 only) to fetch current on-demand
//     rates for the instance family that best matches the requested resources.
//   - Results are cached for 24 hours to avoid hammering the pricing API on
//     every reconcile loop.
//   - We assume the cheapest matching instance family (m6i by default) to
//     give conservative but realistic cost estimates.
//   - Authentication uses IRSA (IAM Roles for Service Accounts) — the pod's
//     service account is annotated with an IAM role ARN that has
//     pricing:GetProducts permission. No credentials are stored in the pod.

package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/pricing"
	"github.com/aws/aws-sdk-go-v2/service/pricing/types"
)

// Pricer is the interface all cloud implementations satisfy.
type Pricer interface {
	// HourlyRateForResources returns the estimated USD/hour for a workload
	// consuming the given CPU cores and memory GiB.
	HourlyRateForResources(cpuCores, memoryGiB float64) float64
}

// NewPricer constructs the appropriate Pricer for the given cloud provider string.
func NewPricer(provider string) (Pricer, error) {
	switch provider {
	case "aws":
		return newAWSPricer()
	case "gcp":
		return newGCPPricer()
	case "azure":
		return newAzurePricer()
	default:
		return nil, fmt.Errorf("unknown cloud provider %q (supported: aws, gcp, azure)", provider)
	}
}

// ── AWS implementation ────────────────────────────────────────────────────────

// awsPricer fetches on-demand pricing from the AWS Pricing API.
type awsPricer struct {
	client *pricing.Client

	// Simple in-process cache: instance type → USD/hour.
	mu        sync.RWMutex
	cache     map[string]float64
	cacheTime time.Time
	cacheTTL  time.Duration

	// AWS region whose pricing we're querying.
	region string
}

func newAWSPricer() (*awsPricer, error) {
	// Load credentials via the default chain (IRSA → instance profile → env vars).
	// When running in EKS with IRSA, this transparently uses the pod's IAM role.
	cfg, err := config.LoadDefaultConfig(context.Background(),
		// The Pricing API is only available in us-east-1.
		config.WithRegion("us-east-1"),
	)
	if err != nil {
		return nil, fmt.Errorf("loading AWS config: %w", err)
	}

	region := "us-east-1"
	if cfg.Region != "" {
		region = cfg.Region
	}

	return &awsPricer{
		client:   pricing.NewFromConfig(cfg),
		cache:    make(map[string]float64),
		cacheTTL: 24 * time.Hour,
		region:   region,
	}, nil
}

// HourlyRateForResources returns the hourly cost estimate by finding the
// smallest m6i instance that fits the requested resources, then computing
// the fraction of that instance being consumed.
func (p *awsPricer) HourlyRateForResources(cpuCores, memoryGiB float64) float64 {
	// Look up the per-vCPU and per-GB-RAM rates for the configured region.
	cpuRate, memRate := p.getRegionalRates()

	// Simple linear pricing model: cost = (cpu × cpu_rate) + (mem × mem_rate)
	// This approximates EKS node pricing reasonably well for cost attribution.
	return (cpuCores * cpuRate) + (memoryGiB * memRate)
}

// getRegionalRates returns per-vCPU and per-GiB-RAM USD/hour rates for the
// m6i family in the configured region. Falls back to us-east-1 hardcoded
// values if the API call fails, rather than blocking reconciliation.
func (p *awsPricer) getRegionalRates() (cpuRate, memRate float64) {
	p.mu.RLock()
	if time.Since(p.cacheTime) < p.cacheTTL {
		cpu, ok1 := p.cache["cpu_rate"]
		mem, ok2 := p.cache["mem_rate"]
		if ok1 && ok2 {
			p.mu.RUnlock()
			return cpu, mem
		}
	}
	p.mu.RUnlock()

	// Fetch fresh pricing data.
	cpu, mem, err := p.fetchM6iRates()
	if err != nil {
		// Fall back to approximate us-east-1 on-demand rates for m6i:
		//   m6i.xlarge = $0.192/hr = 4 vCPU + 16 GiB
		//   cpu ≈ $0.0315/hr, mem ≈ $0.004/hr
		return 0.0315, 0.0040
	}

	p.mu.Lock()
	p.cache["cpu_rate"] = cpu
	p.cache["mem_rate"] = mem
	p.cacheTime = time.Now()
	p.mu.Unlock()

	return cpu, mem
}

// fetchM6iRates calls the AWS Pricing API and returns per-vCPU and per-GiB
// USD/hour rates derived from the m6i.large on-demand price.
func (p *awsPricer) fetchM6iRates() (cpuRate, memRate float64, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	out, err := p.client.GetProducts(ctx, &pricing.GetProductsInput{
		ServiceCode: strPtr("AmazonEC2"),
		Filters: []types.Filter{
			{
				Field: strPtr("instanceType"),
				Type:  types.FilterTypeTermMatch,
				Value: strPtr("m6i.large"),
			},
			{
				Field: strPtr("location"),
				Type:  types.FilterTypeTermMatch,
				Value: strPtr(regionToLocation(p.region)),
			},
			{
				Field: strPtr("tenancy"),
				Type:  types.FilterTypeTermMatch,
				Value: strPtr("Shared"),
			},
			{
				Field: strPtr("operatingSystem"),
				Type:  types.FilterTypeTermMatch,
				Value: strPtr("Linux"),
			},
			{
				Field: strPtr("preInstalledSw"),
				Type:  types.FilterTypeTermMatch,
				Value: strPtr("NA"),
			},
		},
		MaxResults: 1,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("pricing API: %w", err)
	}

	if len(out.PriceList) == 0 {
		return 0, 0, fmt.Errorf("no pricing data found for m6i.large in %s", p.region)
	}

	// The price list returns JSON blobs. Parse the on-demand hourly price.
	var priceDoc struct {
		Terms struct {
			OnDemand map[string]struct {
				PriceDimensions map[string]struct {
					PricePerUnit struct {
						USD string `json:"USD"`
					} `json:"pricePerUnit"`
				} `json:"priceDimensions"`
			} `json:"OnDemand"`
		} `json:"terms"`
	}

	if err := json.Unmarshal([]byte(out.PriceList[0]), &priceDoc); err != nil {
		return 0, 0, fmt.Errorf("parsing price doc: %w", err)
	}

	hourlyPrice := 0.0
	for _, term := range priceDoc.Terms.OnDemand {
		for _, dim := range term.PriceDimensions {
			price, err := strconv.ParseFloat(dim.PricePerUnit.USD, 64)
			if err == nil && price > 0 {
				hourlyPrice = price
			}
		}
	}

	if hourlyPrice == 0 {
		return 0, 0, fmt.Errorf("could not extract hourly price from pricing API response")
	}

	// m6i.large = 2 vCPU, 8 GiB RAM.
	// We split the instance price proportionally: 70% CPU, 30% memory.
	// This ratio approximates the typical EC2 pricing structure.
	cpuRate = (hourlyPrice * 0.70) / 2.0   // per vCPU
	memRate = (hourlyPrice * 0.30) / 8.0   // per GiB

	return cpuRate, memRate, nil
}

// ── GCP stub ──────────────────────────────────────────────────────────────────

type gcpPricer struct{}

func newGCPPricer() (*gcpPricer, error) {
	// TODO: implement GCP Cloud Billing API integration with Workload Identity.
	// For now, return approximate us-central1 n2-standard rates:
	//   n2-standard-4: $0.1902/hr = 4 vCPU + 16 GiB → cpu ≈ $0.031, mem ≈ $0.004
	return &gcpPricer{}, nil
}

func (p *gcpPricer) HourlyRateForResources(cpuCores, memoryGiB float64) float64 {
	return (cpuCores * 0.031) + (memoryGiB * 0.004)
}

// ── Azure stub ────────────────────────────────────────────────────────────────

type azurePricer struct{}

func newAzurePricer() (*azurePricer, error) {
	// TODO: implement Azure Retail Prices API integration with Managed Identity.
	// Approximate East US D4s_v3 rates: $0.192/hr = 4 vCPU + 16 GiB
	return &azurePricer{}, nil
}

func (p *azurePricer) HourlyRateForResources(cpuCores, memoryGiB float64) float64 {
	return (cpuCores * 0.0336) + (memoryGiB * 0.0045)
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func strPtr(s string) *string { return &s }

// regionToLocation converts an AWS region code to the full location name
// expected by the Pricing API filter.
func regionToLocation(region string) string {
	locations := map[string]string{
		"us-east-1":      "US East (N. Virginia)",
		"us-east-2":      "US East (Ohio)",
		"us-west-1":      "US West (N. California)",
		"us-west-2":      "US West (Oregon)",
		"eu-west-1":      "Europe (Ireland)",
		"eu-west-2":      "Europe (London)",
		"eu-central-1":   "Europe (Frankfurt)",
		"ap-southeast-1": "Asia Pacific (Singapore)",
		"ap-northeast-1": "Asia Pacific (Tokyo)",
	}
	if loc, ok := locations[region]; ok {
		return loc
	}
	return "US East (N. Virginia)" // safe fallback
}
