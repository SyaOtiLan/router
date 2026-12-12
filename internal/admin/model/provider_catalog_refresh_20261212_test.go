package model

import (
	"reflect"
	"slices"
	"testing"
)

func TestProviderCatalogRefresh20261212OpenAIGPT63Astra(t *testing.T) {
	details := providerMigrationDetailsByProvider(t)["openai"]
	got, ok := details["gpt-6.3-astra"]
	if !ok {
		t.Fatal("gpt-6.3-astra missing from official OpenAI catalog")
	}
	if got.Status != ProviderModelStatusActive || got.IsDeleted || got.Type != ProviderModelTypeText {
		t.Fatalf("unexpected lifecycle or type: %#v", got)
	}
	if !slices.Equal(got.SupportedEndpoints, []string{ChannelModelEndpointChat, ChannelModelEndpointResponses}) {
		t.Fatalf("endpoints=%#v", got.SupportedEndpoints)
	}
	if got.Specification == nil {
		t.Fatal("endpoint specifications missing")
	}
	for endpoint, modalities := range map[string][]string{
		ChannelModelEndpointChat:      {"image", "text"},
		ChannelModelEndpointResponses: {"audio", "image", "text"},
	} {
		specification := got.Specification.Endpoints[endpoint]
		if !slices.Equal(specification.InputModalities, modalities) ||
			!slices.Equal(specification.OutputModalities, []string{"text"}) {
			t.Fatalf("%s modalities=%#v", endpoint, specification)
		}
	}
	if got.InputPrice != 0.008 || got.OutputPrice != 0.04 || got.PriceUnit != ProviderPriceUnitPer1KTokens || got.Currency != ProviderPriceCurrencyUSD {
		t.Fatalf("standard pricing=%#v", got)
	}
	if !ProviderModelTagsContain(got.Tags, ProviderModelTagAudio) ||
		!ProviderModelTagsContain(got.Tags, ProviderModelTagReasoning) ||
		!ProviderModelTagsContain(got.Tags, ProviderModelTagToolCalling) ||
		!ProviderModelTagsContain(got.Tags, ProviderModelTagVision) ||
		!ProviderModelTagsContain(got.Tags, ProviderModelTagStructuredOutput) {
		t.Fatalf("capabilities=%#v", got.Tags)
	}
	if len(got.PriceComponents) != 5 {
		t.Fatalf("price component count=%d, want 5", len(got.PriceComponents))
	}
	seen := make(map[string]bool)
	for _, component := range got.PriceComponents {
		seen[component.Component+"|"+component.Condition] = true
	}
	for _, key := range []string{
		ProviderModelPriceComponentTextCacheRead + "|prompt_tokens_lte=272000",
		ProviderModelPriceComponentTextCacheWrite + "|prompt_tokens_lte=272000",
		ProviderModelPriceComponentText + "|prompt_tokens_gt=272000",
		ProviderModelPriceComponentTextCacheRead + "|prompt_tokens_gt=272000",
		ProviderModelPriceComponentTextCacheWrite + "|prompt_tokens_gt=272000",
	} {
		if !seen[key] {
			t.Fatalf("missing price component %q", key)
		}
	}

	pricing := ResolvedModelPricing{
		Model: got.Model, InputPrice: got.InputPrice, OutputPrice: got.OutputPrice,
		PriceUnit: got.PriceUnit, Currency: got.Currency, PriceComponents: got.PriceComponents,
	}
	shortContext := ResolveTextUsagePricing(pricing, ChannelModelEndpointResponses, 272000, 100)
	if shortContext.InputPrice != 0.008 || shortContext.OutputPrice != 0.04 {
		t.Fatalf("short-context prices=%v/%v", shortContext.InputPrice, shortContext.OutputPrice)
	}
	longContext := ResolveTextUsagePricing(pricing, ChannelModelEndpointResponses, 272001, 100)
	if longContext.InputPrice != 0.016 || longContext.OutputPrice != 0.06 {
		t.Fatalf("long-context prices=%v/%v", longContext.InputPrice, longContext.OutputPrice)
	}
	for _, tt := range []struct {
		component string
		prompt    string
		want      float64
	}{
		{ProviderModelPriceComponentTextCacheRead, "272000", 0.0004},
		{ProviderModelPriceComponentTextCacheRead, "272001", 0.0008},
		{ProviderModelPriceComponentTextCacheWrite, "272000", 0.01},
		{ProviderModelPriceComponentTextCacheWrite, "272001", 0.02},
	} {
		component, ok := SelectProviderPriceComponent(got.PriceComponents, tt.component, map[string]string{
			"mode": "standard", "prompt_tokens": tt.prompt,
		})
		if !ok || component.InputPrice != tt.want {
			t.Fatalf("%s at %s tokens=%#v, want input price %v", tt.component, tt.prompt, component, tt.want)
		}
	}
}

func TestProviderCatalogRefresh20261212OpenAIGPT63AstraIsIdempotent(t *testing.T) {
	db := newProviderMigrationTestDB(t)
	var migration *versionedMigration
	for _, candidate := range mainVersionedMigrations() {
		if candidate.Version == "202612121200_refresh_openai_gpt63_astra_catalog" {
			migration = &candidate
			break
		}
	}
	if migration == nil {
		t.Fatal("GPT-6.3 Astra versioned migration is not registered")
	}
	for range 2 {
		if err := runVersionedMigrations(db, migrationScopeMain, []versionedMigration{*migration}); err != nil {
			t.Fatal(err)
		}
	}
	if err := migration.Up(db); err != nil {
		t.Fatal(err)
	}
	var modelCount, componentCount int64
	if err := db.Model(&ProviderModel{}).Where("provider = ? AND model = ?", "openai", "gpt-6.3-astra").Count(&modelCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&ProviderModelPriceComponent{}).Where("provider = ? AND model = ?", "openai", "gpt-6.3-astra").Count(&componentCount).Error; err != nil {
		t.Fatal(err)
	}
	if modelCount != 1 || componentCount != 5 {
		t.Fatalf("rows=%d model(s), %d component(s), want 1 and 5", modelCount, componentCount)
	}
	catalog, err := LoadProviderModelDetailsMapForProviders(db, []string{"openai"})
	if err != nil {
		t.Fatal(err)
	}
	want := providerMigrationDetailsByProvider(t)["openai"]["gpt-6.3-astra"]
	for _, got := range catalog["openai"] {
		if got.Model != want.Model {
			continue
		}
		got.UpdatedAt = want.UpdatedAt
		for i := range got.PriceComponents {
			got.PriceComponents[i].UpdatedAt = 0
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("persisted catalog differs from migration seed: got %#v, want %#v", got, want)
		}
		return
	}
	t.Fatal("persisted model missing from catalog lookup")
}
