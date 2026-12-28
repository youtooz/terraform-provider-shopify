package metaobjectdefinition_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/pflege-de-labs/terraform-provider-shopify/internal/acctest"
	"github.com/pflege-de-labs/terraform-provider-shopify/internal/client"
	"github.com/pflege-de-labs/terraform-provider-shopify/internal/resources/metaobjectdefinition"
)

func TestMetaobjectDefinition_ValidateCapabilitiesAndSelfRef(t *testing.T) {
	baseProvider := `
provider "shopify" {
  store_domain = "example.myshopify.com"
  access_token = "unused"
}
`
	cases := []struct {
		name string
		body string
		want *regexp.Regexp
	}{
		{
			name: "online_store_url_handle requires online_store = true",
			body: `
  name         = "Bad"
  capabilities = { online_store_url_handle = "help" }
  field {
    key  = "title"
    name = "Title"
    type = "single_line_text_field"
  }
`,
			want: regexp.MustCompile(`online_store must be true`),
		},
		{
			name: "renderable_meta_title_key requires renderable = true",
			body: `
  name         = "Bad"
  capabilities = { renderable = false, renderable_meta_title_key = "title" }
  field {
    key  = "title"
    name = "Title"
    type = "single_line_text_field"
  }
`,
			want: regexp.MustCompile(`renderable must be true`),
		},
		{
			name: "all self-referential fields rejected",
			body: `
  name = "OnlySelf"
  field {
    key         = "related"
    name        = "Related"
    type        = "list.metaobject_reference"
    validations = { metaobject_definition_id = "self" }
  }
`,
			want: regexp.MustCompile(`At least one field must not reference "self"`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
				Steps: []tfresource.TestStep{{
					Config:      baseProvider + config("tfacc_val", tc.body),
					PlanOnly:    true,
					ExpectError: tc.want,
				}},
			})
		})
	}
}

func TestMetaobjectDefinition_ValidateDuplicateKeysWithCrossResourceRef(t *testing.T) {
	// Even when another field references an unknown cross-resource `.id`, duplicate key validation must still fire.
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{{
			Config: `
provider "shopify" {
  store_domain = "example.myshopify.com"
  access_token = "unused"
}

resource "shopify_metaobject_definition" "child" {
  type = "tfacc_child"
  name = "Child"
  field {
    key  = "title"
    name = "Title"
    type = "single_line_text_field"
  }
}

resource "shopify_metaobject_definition" "parent" {
  type = "tfacc_parent"
  name = "Parent"
  field {
    key  = "items"
    name = "Items"
    type = "list.metaobject_reference"
    validations = {
      metaobject_definition_id = shopify_metaobject_definition.child.id
    }
  }
  field {
    key  = "items"
    name = "Items duplicate"
    type = "single_line_text_field"
  }
}
`,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Field keys must be unique: items`),
		}},
	})
}

func TestMetaobjectDefinition_ValidateCrossResourceRefUnknownElement(t *testing.T) {
	// Cross-resource references leave validations.<key> unknown while the map itself is known.
	// ValidateConfig must not fail with a Value Conversion Error during plan/validate.
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{{
			Config: `
provider "shopify" {
  store_domain = "example.myshopify.com"
  access_token = "unused"
}

resource "shopify_metaobject_definition" "child" {
  type = "tfacc_child"
  name = "Child"
  field {
    key  = "title"
    name = "Title"
    type = "single_line_text_field"
  }
}

resource "shopify_metaobject_definition" "parent" {
  type = "tfacc_parent"
  name = "Parent"
  field {
    key  = "items"
    name = "Items"
    type = "list.metaobject_reference"
    validations = {
      metaobject_definition_id = shopify_metaobject_definition.child.id
    }
  }
}
`,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		}},
	})
}

type rewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	cloned.URL.Scheme = rt.target.Scheme
	cloned.URL.Host = rt.target.Host
	return rt.base.RoundTrip(cloned)
}

func newMockClient(t *testing.T, srv *httptest.Server) *client.Client {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse mock server url: %v", err)
	}
	c, err := client.New(client.Config{
		StoreDomain: "mock.myshopify.com",
		AccessToken: "shpat_mock",
		HTTPClient:  &http.Client{Transport: rewriteTransport{target: u, base: srv.Client().Transport}},
	})
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}
	return c
}

type gqlRequest struct {
	Query     string          `json:"query"`
	Variables json.RawMessage `json:"variables"`
}

func newConfiguredResource(t *testing.T, srv *httptest.Server) (*metaobjectdefinition.Resource, resource.SchemaResponse, resource.IdentitySchemaResponse) {
	t.Helper()
	ctx := context.Background()
	r, ok := metaobjectdefinition.NewResource().(*metaobjectdefinition.Resource)
	if !ok {
		t.Fatalf("unexpected resource type")
	}
	var cfgResp resource.ConfigureResponse
	r.Configure(ctx, resource.ConfigureRequest{ProviderData: newMockClient(t, srv)}, &cfgResp)
	if cfgResp.Diagnostics.HasError() {
		t.Fatalf("configure diags: %v", cfgResp.Diagnostics)
	}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	var idSchemaResp resource.IdentitySchemaResponse
	r.IdentitySchema(ctx, resource.IdentitySchemaRequest{}, &idSchemaResp)
	return r, schemaResp, idSchemaResp
}

type capState struct {
	Publishable                  types.Bool   `tfsdk:"publishable"`
	Translatable                 types.Bool   `tfsdk:"translatable"`
	Renderable                   types.Bool   `tfsdk:"renderable"`
	RenderableMetaTitleKey       types.String `tfsdk:"renderable_meta_title_key"`
	RenderableMetaDescriptionKey types.String `tfsdk:"renderable_meta_description_key"`
	OnlineStore                  types.Bool   `tfsdk:"online_store"`
	OnlineStoreURLHandle         types.String `tfsdk:"online_store_url_handle"`
}

type accState struct {
	Admin           types.String `tfsdk:"admin"`
	Storefront      types.String `tfsdk:"storefront"`
	CustomerAccount types.String `tfsdk:"customer_account"`
}

type fullState struct {
	ID                types.String                      `tfsdk:"id"`
	Type              types.String                      `tfsdk:"type"`
	Name              types.String                      `tfsdk:"name"`
	Description       types.String                      `tfsdk:"description"`
	DisplayNameKey    types.String                      `tfsdk:"display_name_key"`
	Access            *accState                         `tfsdk:"access"`
	Capabilities      *capState                         `tfsdk:"capabilities"`
	Fields            []metaobjectdefinition.FieldModel `tfsdk:"field"`
	AllowDataDeletion types.Bool                        `tfsdk:"allow_data_deletion"`
}

func TestMetaobjectDefinition_CreateAndUpdateWithOnlineStoreAndSelfRef(t *testing.T) {
	const defID = "gid://shopify/MetaobjectDefinition/777"
	var calls []gqlRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req gqlRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("decode gql req: %v", err)
		}
		calls = append(calls, req)
		w.Header().Set("Content-Type", "application/json")

		switch {
		case strings.Contains(req.Query, "CreateMetaobjectDefinition"):
			_, _ = w.Write([]byte(`{"data":{"metaobjectDefinitionCreate":{"metaobjectDefinition":{` +
				`"id":"` + defID + `","type":"help_article","name":"Help article","description":"","displayNameKey":"title",` +
				`"access":{"admin":"PUBLIC_READ_WRITE","storefront":"PUBLIC_READ","customerAccount":"NONE"},` +
				`"capabilities":{"publishable":{"enabled":true},"translatable":{"enabled":false},` +
				`"renderable":{"enabled":true,"data":{"metaTitleKey":"title","metaDescriptionKey":"summary"}},` +
				`"onlineStore":{"enabled":true,"data":{"urlHandle":"help"}}},` +
				`"fieldDefinitions":[` +
				`{"key":"title","name":"Title","description":"","required":true,"type":{"name":"single_line_text_field"},"validations":[]},` +
				`{"key":"summary","name":"Summary","description":"","required":false,"type":{"name":"single_line_text_field"},"validations":[]}` +
				`]},"userErrors":[]}}}`))
		case strings.Contains(req.Query, "UpdateMetaobjectDefinition"):
			urlHandle := "help"
			if len(calls) >= 3 {
				urlHandle = "help-v2"
			}
			_, _ = w.Write([]byte(`{"data":{"metaobjectDefinitionUpdate":{"metaobjectDefinition":{` +
				`"id":"` + defID + `","type":"help_article","name":"Help article","description":"","displayNameKey":"title",` +
				`"access":{"admin":"PUBLIC_READ_WRITE","storefront":"PUBLIC_READ","customerAccount":"NONE"},` +
				`"capabilities":{"publishable":{"enabled":true},"translatable":{"enabled":false},` +
				`"renderable":{"enabled":true,"data":{"metaTitleKey":"title","metaDescriptionKey":"summary"}},` +
				`"onlineStore":{"enabled":true,"data":{"urlHandle":"` + urlHandle + `"}}},` +
				`"fieldDefinitions":[` +
				`{"key":"title","name":"Title","description":"","required":true,"type":{"name":"single_line_text_field"},"validations":[]},` +
				`{"key":"related","name":"Related","description":"","required":false,"type":{"name":"list.metaobject_reference"},"validations":[{"name":"metaobject_definition_id","value":"` + defID + `"}]},` +
				`{"key":"summary","name":"Summary","description":"","required":false,"type":{"name":"single_line_text_field"},"validations":[]}` +
				`]},"userErrors":[]}}}`))
		default:
			t.Fatalf("unexpected query: %s", req.Query)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	r, schemaResp, idSchemaResp := newConfiguredResource(t, srv)

	selfVal, _ := types.MapValueFrom(ctx, types.StringType, map[string]string{"metaobject_definition_id": "self"})
	m := fullState{
		ID:             types.StringUnknown(),
		Type:           types.StringValue("help_article"),
		Name:           types.StringValue("Help article"),
		Description:    types.StringNull(),
		DisplayNameKey: types.StringValue("title"),
		Access: &accState{
			Admin:           types.StringNull(),
			Storefront:      types.StringValue("PUBLIC_READ"),
			CustomerAccount: types.StringNull(),
		},
		Capabilities: &capState{
			Publishable:                  types.BoolValue(true),
			Translatable:                 types.BoolNull(),
			Renderable:                   types.BoolValue(true),
			RenderableMetaTitleKey:       types.StringValue("title"),
			RenderableMetaDescriptionKey: types.StringValue("summary"),
			OnlineStore:                  types.BoolValue(true),
			OnlineStoreURLHandle:         types.StringValue("help"),
		},
		Fields: []metaobjectdefinition.FieldModel{
			{Key: types.StringValue("title"), Type: types.StringValue("single_line_text_field"), Name: types.StringValue("Title"), Description: types.StringNull(), Required: types.BoolValue(true), Validations: types.MapNull(types.StringType)},
			{Key: types.StringValue("related"), Type: types.StringValue("list.metaobject_reference"), Name: types.StringValue("Related"), Description: types.StringNull(), Required: types.BoolValue(false), Validations: selfVal},
			{Key: types.StringValue("summary"), Type: types.StringValue("single_line_text_field"), Name: types.StringValue("Summary"), Description: types.StringNull(), Required: types.BoolValue(false), Validations: types.MapNull(types.StringType)},
		},
		AllowDataDeletion: types.BoolValue(false),
	}

	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if d := plan.Set(ctx, &m); d.HasError() {
		t.Fatalf("plan.Set: %v", d)
	}
	cfg := tfsdk.Config{Schema: schemaResp.Schema, Raw: plan.Raw}
	createResp := resource.CreateResponse{
		State:    tfsdk.State{Schema: schemaResp.Schema},
		Identity: &tfsdk.ResourceIdentity{Schema: idSchemaResp.IdentitySchema},
	}

	r.Create(ctx, resource.CreateRequest{Config: cfg, Plan: plan}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("Create diags: %v", createResp.Diagnostics)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 GraphQL calls (create + update), got %d", len(calls))
	}

	var createVars struct {
		Definition struct {
			Capabilities struct {
				Renderable struct {
					Enabled bool `json:"enabled"`
					Data    struct {
						MetaTitleKey       string `json:"metaTitleKey"`
						MetaDescriptionKey string `json:"metaDescriptionKey"`
					} `json:"data"`
				} `json:"renderable"`
				OnlineStore struct {
					Enabled bool `json:"enabled"`
					Data    struct {
						URLHandle string `json:"urlHandle"`
					} `json:"data"`
				} `json:"onlineStore"`
			} `json:"capabilities"`
			FieldDefinitions []struct {
				Key string `json:"key"`
			} `json:"fieldDefinitions"`
		} `json:"definition"`
	}
	if err := json.Unmarshal(calls[0].Variables, &createVars); err != nil {
		t.Fatalf("unmarshal create vars: %v", err)
	}
	if !createVars.Definition.Capabilities.OnlineStore.Enabled || createVars.Definition.Capabilities.OnlineStore.Data.URLHandle != "help" {
		t.Fatalf("unexpected onlineStore input: %+v", createVars.Definition.Capabilities.OnlineStore)
	}
	if !createVars.Definition.Capabilities.Renderable.Enabled ||
		createVars.Definition.Capabilities.Renderable.Data.MetaTitleKey != "title" ||
		createVars.Definition.Capabilities.Renderable.Data.MetaDescriptionKey != "summary" {
		t.Fatalf("unexpected renderable input: %+v", createVars.Definition.Capabilities.Renderable)
	}
	if len(createVars.Definition.FieldDefinitions) != 2 {
		t.Fatalf("expected 2 initial fields in Create, got %d", len(createVars.Definition.FieldDefinitions))
	}

	var step2Vars struct {
		Definition struct {
			FieldDefinitions []struct {
				Create *struct {
					Key         string `json:"key"`
					Validations []struct {
						Name  string `json:"name"`
						Value string `json:"value"`
					} `json:"validations"`
				} `json:"create"`
			} `json:"fieldDefinitions"`
		} `json:"definition"`
	}
	if err := json.Unmarshal(calls[1].Variables, &step2Vars); err != nil {
		t.Fatalf("unmarshal step2 vars: %v", err)
	}
	if len(step2Vars.Definition.FieldDefinitions) != 3 || step2Vars.Definition.FieldDefinitions[1].Create == nil {
		t.Fatalf("expected related field created at index 1: %+v", step2Vars.Definition.FieldDefinitions)
	}
	if got := step2Vars.Definition.FieldDefinitions[1].Create.Validations[0].Value; got != defID {
		t.Fatalf("expected self validation resolved to %s, got %q", defID, got)
	}

	var got fullState
	if d := createResp.State.Get(ctx, &got); d.HasError() {
		t.Fatalf("state.Get: %v", d)
	}
	if got.ID.ValueString() != defID {
		t.Fatalf("state id = %q, want %q", got.ID.ValueString(), defID)
	}
	if !got.Capabilities.OnlineStore.ValueBool() || got.Capabilities.OnlineStoreURLHandle.ValueString() != "help" {
		t.Fatalf("unexpected online_store state: %+v", got.Capabilities)
	}
	var gotVals map[string]string
	got.Fields[1].Validations.ElementsAs(ctx, &gotVals, false)
	if gotVals["metaobject_definition_id"] != "self" {
		t.Fatalf("expected normalized state validation 'self', got %+v", gotVals)
	}

	// Now exercise Update: change online_store_url_handle and confirm self-ref stays resolved to defID in API and normalized to "self" in state.
	updated := got
	updated.Capabilities = &capState{
		Publishable:                  types.BoolValue(true),
		Translatable:                 types.BoolNull(),
		Renderable:                   types.BoolValue(true),
		RenderableMetaTitleKey:       types.StringValue("title"),
		RenderableMetaDescriptionKey: types.StringValue("summary"),
		OnlineStore:                  types.BoolValue(true),
		OnlineStoreURLHandle:         types.StringValue("help-v2"),
	}
	updPlan := tfsdk.Plan{Schema: schemaResp.Schema}
	if d := updPlan.Set(ctx, &updated); d.HasError() {
		t.Fatalf("updPlan.Set: %v", d)
	}
	updCfg := tfsdk.Config{Schema: schemaResp.Schema, Raw: updPlan.Raw}
	updResp := resource.UpdateResponse{
		State:    tfsdk.State{Schema: schemaResp.Schema},
		Identity: &tfsdk.ResourceIdentity{Schema: idSchemaResp.IdentitySchema},
	}
	r.Update(ctx, resource.UpdateRequest{Config: updCfg, Plan: updPlan, State: createResp.State}, &updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("Update diags: %v", updResp.Diagnostics)
	}
	var gotAfter fullState
	if d := updResp.State.Get(ctx, &gotAfter); d.HasError() {
		t.Fatalf("state.Get after update: %v", d)
	}
	if gotAfter.Capabilities.OnlineStoreURLHandle.ValueString() != "help-v2" {
		t.Fatalf("online_store_url_handle = %q, want help-v2", gotAfter.Capabilities.OnlineStoreURLHandle.ValueString())
	}
	gotVals = nil
	gotAfter.Fields[1].Validations.ElementsAs(ctx, &gotVals, false)
	if gotVals["metaobject_definition_id"] != "self" {
		t.Fatalf("expected normalized state validation 'self' after update, got %+v", gotVals)
	}
}

func TestMetaobjectDefinition_CreateSelfRefFailureRollsBackCleanly(t *testing.T) {
	const defID = "gid://shopify/MetaobjectDefinition/887"
	var deletedID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req gqlRequest
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "CreateMetaobjectDefinition"):
			_, _ = w.Write([]byte(`{"data":{"metaobjectDefinitionCreate":{"metaobjectDefinition":{` +
				`"id":"` + defID + `","type":"help_article","name":"Help article","description":"","displayNameKey":"title",` +
				`"access":{"admin":"PUBLIC_READ_WRITE","storefront":"PUBLIC_READ","customerAccount":"NONE"},` +
				`"capabilities":{"publishable":{"enabled":false},"translatable":{"enabled":false},"renderable":{"enabled":false,"data":null},"onlineStore":{"enabled":false,"data":null}},` +
				`"fieldDefinitions":[{"key":"title","name":"Title","description":"","required":true,"type":{"name":"single_line_text_field"},"validations":[]}]` +
				`},"userErrors":[]}}}`))
		case strings.Contains(req.Query, "DeleteMetaobjectDefinition"):
			var v struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(req.Variables, &v)
			deletedID = v.ID
			_, _ = w.Write([]byte(`{"data":{"metaobjectDefinitionDelete":{"deletedId":"` + defID + `","userErrors":[]}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"metaobjectDefinitionUpdate":{"metaobjectDefinition":null,"userErrors":[{"field":["definition","fieldDefinitions"],"message":"boom"}]}}}`))
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	r, schemaResp, idSchemaResp := newConfiguredResource(t, srv)

	selfVal, _ := types.MapValueFrom(ctx, types.StringType, map[string]string{"metaobject_definition_id": "self"})
	m := fullState{
		ID:             types.StringUnknown(),
		Type:           types.StringValue("help_article"),
		Name:           types.StringValue("Help article"),
		Description:    types.StringNull(),
		DisplayNameKey: types.StringValue("title"),
		Fields: []metaobjectdefinition.FieldModel{
			{Key: types.StringValue("title"), Type: types.StringValue("single_line_text_field"), Name: types.StringValue("Title"), Description: types.StringNull(), Required: types.BoolValue(true), Validations: types.MapNull(types.StringType)},
			{Key: types.StringValue("related"), Type: types.StringValue("list.metaobject_reference"), Name: types.StringValue("Related"), Description: types.StringNull(), Required: types.BoolValue(false), Validations: selfVal},
		},
		AllowDataDeletion: types.BoolValue(false),
	}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if d := plan.Set(ctx, &m); d.HasError() {
		t.Fatalf("plan.Set: %v", d)
	}
	cfg := tfsdk.Config{Schema: schemaResp.Schema, Raw: plan.Raw}
	resp := resource.CreateResponse{
		State:    tfsdk.State{Schema: schemaResp.Schema},
		Identity: &tfsdk.ResourceIdentity{Schema: idSchemaResp.IdentitySchema},
	}

	r.Create(ctx, resource.CreateRequest{Config: cfg, Plan: plan}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected error diagnostic from failed step-2 update")
	}
	if deletedID != defID {
		t.Fatalf("expected rollback delete of %q, got %q", defID, deletedID)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatalf("expected empty state after clean rollback so resource is not tainted")
	}
}

func TestMetaobjectDefinition_CreateSelfRefRollbackFailurePersistsState(t *testing.T) {
	const defID = "gid://shopify/MetaobjectDefinition/888"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req gqlRequest
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "CreateMetaobjectDefinition"):
			_, _ = w.Write([]byte(`{"data":{"metaobjectDefinitionCreate":{"metaobjectDefinition":{` +
				`"id":"` + defID + `","type":"help_article","name":"Help article","description":"","displayNameKey":"title",` +
				`"access":{"admin":"PUBLIC_READ_WRITE","storefront":"PUBLIC_READ","customerAccount":"NONE"},` +
				`"capabilities":{"publishable":{"enabled":false},"translatable":{"enabled":false},"renderable":{"enabled":false,"data":null},"onlineStore":{"enabled":false,"data":null}},` +
				`"fieldDefinitions":[{"key":"title","name":"Title","description":"","required":true,"type":{"name":"single_line_text_field"},"validations":[]}]` +
				`},"userErrors":[]}}}`))
		case strings.Contains(req.Query, "DeleteMetaobjectDefinition"):
			_, _ = w.Write([]byte(`{"data":{"metaobjectDefinitionDelete":{"deletedId":null,"userErrors":[{"field":["id"],"message":"delete blocked"}]}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"metaobjectDefinitionUpdate":{"metaobjectDefinition":null,"userErrors":[{"field":["definition","fieldDefinitions"],"message":"boom"}]}}}`))
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	r, schemaResp, idSchemaResp := newConfiguredResource(t, srv)

	selfVal, _ := types.MapValueFrom(ctx, types.StringType, map[string]string{"metaobject_definition_id": "self"})
	m := fullState{
		ID:             types.StringUnknown(),
		Type:           types.StringValue("help_article"),
		Name:           types.StringValue("Help article"),
		Description:    types.StringNull(),
		DisplayNameKey: types.StringValue("title"),
		Access:         nil,
		Capabilities:   nil,
		Fields: []metaobjectdefinition.FieldModel{
			{Key: types.StringValue("title"), Type: types.StringValue("single_line_text_field"), Name: types.StringValue("Title"), Description: types.StringNull(), Required: types.BoolValue(true), Validations: types.MapNull(types.StringType)},
			{Key: types.StringValue("related"), Type: types.StringValue("list.metaobject_reference"), Name: types.StringValue("Related"), Description: types.StringNull(), Required: types.BoolValue(false), Validations: selfVal},
		},
		AllowDataDeletion: types.BoolValue(false),
	}
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	if d := plan.Set(ctx, &m); d.HasError() {
		t.Fatalf("plan.Set: %v", d)
	}
	cfg := tfsdk.Config{Schema: schemaResp.Schema, Raw: plan.Raw}
	resp := resource.CreateResponse{
		State:    tfsdk.State{Schema: schemaResp.Schema},
		Identity: &tfsdk.ResourceIdentity{Schema: idSchemaResp.IdentitySchema},
	}

	r.Create(ctx, resource.CreateRequest{Config: cfg, Plan: plan}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected error diagnostic from failed step-2 update")
	}
	var got fullState
	if d := resp.State.Get(ctx, &got); d.HasError() {
		t.Fatalf("expected partial state to be persisted when rollback fails, got error: %v", d)
	}
	if got.ID.ValueString() != defID {
		t.Fatalf("expected persisted ID %q, got %q", defID, got.ID.ValueString())
	}
}

func TestMetaobjectDefinition_ModifyPlanCapabilityTransitions(t *testing.T) {
	ctx := context.Background()
	r, ok := metaobjectdefinition.NewResource().(*metaobjectdefinition.Resource)
	if !ok {
		t.Fatalf("unexpected resource type")
	}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	baseFields := []metaobjectdefinition.FieldModel{
		{Key: types.StringValue("title"), Type: types.StringValue("single_line_text_field"), Name: types.StringValue("Title"), Description: types.StringNull(), Required: types.BoolValue(true), Validations: types.MapNull(types.StringType)},
	}

	// Case 1: disabling renderable and online_store must plan null for dependent attributes.
	stateM := fullState{
		ID:             types.StringValue("gid://shopify/MetaobjectDefinition/1"),
		Type:           types.StringValue("help_article"),
		Name:           types.StringValue("Help"),
		Description:    types.StringValue(""),
		DisplayNameKey: types.StringValue("title"),
		Capabilities: &capState{
			Publishable:                  types.BoolValue(true),
			Translatable:                 types.BoolValue(false),
			Renderable:                   types.BoolValue(true),
			RenderableMetaTitleKey:       types.StringValue("title"),
			RenderableMetaDescriptionKey: types.StringValue("summary"),
			OnlineStore:                  types.BoolValue(true),
			OnlineStoreURLHandle:         types.StringValue("help"),
		},
		Fields:            baseFields,
		AllowDataDeletion: types.BoolValue(false),
	}
	// Simulate prior UseStateForUnknownIncludingNull copying stale values into the plan while capabilities are turned off.
	planM := stateM
	planM.Capabilities = &capState{
		Publishable:                  types.BoolValue(true),
		Translatable:                 types.BoolValue(false),
		Renderable:                   types.BoolValue(false),
		RenderableMetaTitleKey:       types.StringValue("title"),
		RenderableMetaDescriptionKey: types.StringValue("summary"),
		OnlineStore:                  types.BoolValue(false),
		OnlineStoreURLHandle:         types.StringValue("help"),
	}
	cfgM := planM
	cfgM.Capabilities = &capState{
		Publishable:                  types.BoolNull(),
		Translatable:                 types.BoolNull(),
		Renderable:                   types.BoolValue(false),
		RenderableMetaTitleKey:       types.StringNull(),
		RenderableMetaDescriptionKey: types.StringNull(),
		OnlineStore:                  types.BoolValue(false),
		OnlineStoreURLHandle:         types.StringNull(),
	}

	state := tfsdk.State{Schema: schemaResp.Schema}
	_ = state.Set(ctx, &stateM)
	plan := tfsdk.Plan{Schema: schemaResp.Schema}
	_ = plan.Set(ctx, &planM)
	cfgPlan := tfsdk.Plan{Schema: schemaResp.Schema}
	_ = cfgPlan.Set(ctx, &cfgM)
	cfg := tfsdk.Config{Schema: schemaResp.Schema, Raw: cfgPlan.Raw}

	mpResp := resource.ModifyPlanResponse{Plan: plan}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: state, Plan: plan, Config: cfg}, &mpResp)
	if mpResp.Diagnostics.HasError() {
		t.Fatalf("ModifyPlan disable diags: %v", mpResp.Diagnostics)
	}
	var got fullState
	if d := mpResp.Plan.Get(ctx, &got); d.HasError() {
		t.Fatalf("plan.Get: %v", d)
	}
	if !got.Capabilities.RenderableMetaTitleKey.IsNull() || !got.Capabilities.RenderableMetaDescriptionKey.IsNull() || !got.Capabilities.OnlineStoreURLHandle.IsNull() {
		t.Fatalf("expected dependent capability attrs to be null when disabled, got %+v", got.Capabilities)
	}

	// Case 2: enabling online_store without an explicit url_handle must plan online_store_url_handle as unknown.
	stateOff := stateM
	stateOff.Capabilities = &capState{
		Publishable:                  types.BoolValue(false),
		Translatable:                 types.BoolValue(false),
		Renderable:                   types.BoolValue(true),
		RenderableMetaTitleKey:       types.StringNull(),
		RenderableMetaDescriptionKey: types.StringNull(),
		OnlineStore:                  types.BoolValue(false),
		OnlineStoreURLHandle:         types.StringNull(),
	}
	planOn := stateOff
	planOn.Capabilities = &capState{
		Publishable:                  types.BoolValue(false),
		Translatable:                 types.BoolValue(false),
		Renderable:                   types.BoolValue(true),
		RenderableMetaTitleKey:       types.StringNull(),
		RenderableMetaDescriptionKey: types.StringNull(),
		OnlineStore:                  types.BoolValue(true),
		OnlineStoreURLHandle:         types.StringNull(),
	}
	cfgOn := planOn
	cfgOn.Capabilities = &capState{
		Publishable:                  types.BoolNull(),
		Translatable:                 types.BoolNull(),
		Renderable:                   types.BoolValue(true),
		RenderableMetaTitleKey:       types.StringNull(),
		RenderableMetaDescriptionKey: types.StringNull(),
		OnlineStore:                  types.BoolValue(true),
		OnlineStoreURLHandle:         types.StringNull(),
	}
	_ = state.Set(ctx, &stateOff)
	_ = plan.Set(ctx, &planOn)
	_ = cfgPlan.Set(ctx, &cfgOn)
	cfg = tfsdk.Config{Schema: schemaResp.Schema, Raw: cfgPlan.Raw}

	mpResp2 := resource.ModifyPlanResponse{Plan: plan}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: state, Plan: plan, Config: cfg}, &mpResp2)
	if mpResp2.Diagnostics.HasError() {
		t.Fatalf("ModifyPlan enable diags: %v", mpResp2.Diagnostics)
	}
	var got2 fullState
	if d := mpResp2.Plan.Get(ctx, &got2); d.HasError() {
		t.Fatalf("plan.Get enable: %v", d)
	}
	if !got2.Capabilities.OnlineStoreURLHandle.IsUnknown() {
		t.Fatalf("expected online_store_url_handle to be unknown when enabling without handle, got %v", got2.Capabilities.OnlineStoreURLHandle)
	}
}

func TestMetaobjectDefinition_SetFromAPIRawPreservesGID(t *testing.T) {
	ctx := context.Background()
	const defID = "gid://shopify/MetaobjectDefinition/999"
	rawJSON := `{
		"id": "` + defID + `",
		"type": "help_article",
		"name": "Help article",
		"capabilities": {
			"publishable": {"enabled": false},
			"translatable": {"enabled": false},
			"renderable": {"enabled": true, "data": {"metaTitleKey": "title", "metaDescriptionKey": "summary"}},
			"onlineStore": {"enabled": true, "data": {"urlHandle": "help"}}
		},
		"fieldDefinitions": [{
			"key": "related",
			"name": "Related",
			"type": {"name": "list.metaobject_reference"},
			"validations": [{"name": "metaobject_definition_id", "value": "` + defID + `"}]
		}]
	}`
	var apiDef client.MetaobjectDefinitionFields
	if err := json.Unmarshal([]byte(rawJSON), &apiDef); err != nil {
		t.Fatalf("unmarshal apiDef: %v", err)
	}

	var resDef, rawDef metaobjectdefinition.Definition
	if d := metaobjectdefinition.SetFromAPI(ctx, &resDef, &apiDef); d.HasError() {
		t.Fatalf("SetFromAPI: %v", d)
	}
	if d := metaobjectdefinition.SetFromAPIRaw(ctx, &rawDef, &apiDef); d.HasError() {
		t.Fatalf("SetFromAPIRaw: %v", d)
	}

	var resVals, rawVals map[string]string
	resDef.Fields[0].Validations.ElementsAs(ctx, &resVals, false)
	rawDef.Fields[0].Validations.ElementsAs(ctx, &rawVals, false)
	if resVals["metaobject_definition_id"] != "self" {
		t.Fatalf("SetFromAPI validation = %q, want self", resVals["metaobject_definition_id"])
	}
	if rawVals["metaobject_definition_id"] != defID {
		t.Fatalf("SetFromAPIRaw validation = %q, want %s", rawVals["metaobject_definition_id"], defID)
	}
}
