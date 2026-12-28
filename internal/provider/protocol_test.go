package provider

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// protoHarness drives the provider over the plugin protocol, the way
// Terraform does, without a Terraform CLI: validate, plan (with the proposed
// new state Terraform would send), apply, refresh, import and destroy. It
// also makes the checks Terraform makes after an apply, so the tests catch
// "inconsistent result after apply" and perpetual diffs offline. The plan and
// apply tests in plan_apply_test.go cover the same ground with a real CLI.
type protoHarness struct {
	t           *testing.T
	srv         tfprotov6.ProviderServer
	resources   map[string]*tfprotov6.Schema
	dataSources map[string]*tfprotov6.Schema
}

// unknownValue marks a configuration value that is unknown at plan time.
type unknownValue struct{}

func newProtoHarness(t *testing.T, baseURL string) *protoHarness {
	t.Helper()
	ctx := context.Background()
	srv, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	schemaResp, err := srv.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	requireNoDiags(t, "GetProviderSchema", schemaResp.Diagnostics)
	h := &protoHarness{t: t, srv: srv, resources: schemaResp.ResourceSchemas, dataSources: schemaResp.DataSourceSchemas}

	cfg := h.value(schemaResp.Provider, map[string]any{"api_key": "test-key", "base_url": baseURL})
	confResp, err := srv.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: h.dynamic(schemaResp.Provider, cfg)})
	if err != nil {
		t.Fatal(err)
	}
	requireNoDiags(t, "ConfigureProvider", confResp.Diagnostics)
	return h
}

func requireNoDiags(t *testing.T, step string, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	if hasErrorDiag(diags) {
		t.Fatalf("%s: %s", step, diagText(diags))
	}
}

func hasErrorDiag(diags []*tfprotov6.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return true
		}
	}
	return false
}

func diagText(diags []*tfprotov6.Diagnostic) string {
	var parts []string
	for _, d := range diags {
		parts = append(parts, fmt.Sprintf("[%v] %s: %s", d.Severity, d.Summary, d.Detail))
	}
	return strings.Join(parts, "\n")
}

// value builds a value of schema's type from Go values: string, bool, int,
// nil, unknownValue{}, []map[string]any for nested lists, []string for string
// lists. Attributes left out are null.
func (h *protoHarness) value(s *tfprotov6.Schema, attrs map[string]any) tftypes.Value {
	h.t.Helper()
	return toTFValue(h.t, s.ValueType(), attrs)
}

func toTFValue(t *testing.T, typ tftypes.Type, v any) tftypes.Value {
	t.Helper()
	switch x := v.(type) {
	case nil:
		return tftypes.NewValue(typ, nil)
	case unknownValue:
		return tftypes.NewValue(typ, tftypes.UnknownValue)
	case tftypes.Value:
		return x
	}
	switch tt := typ.(type) {
	case tftypes.Object:
		in, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("want map[string]any for %s, got %T", typ, v)
		}
		for k := range in {
			if _, ok := tt.AttributeTypes[k]; !ok {
				t.Fatalf("unknown attribute %q", k)
			}
		}
		vals := map[string]tftypes.Value{}
		for name, at := range tt.AttributeTypes {
			vals[name] = toTFValue(t, at, in[name])
		}
		return tftypes.NewValue(tt, vals)
	case tftypes.List:
		var elems []tftypes.Value
		switch xs := v.(type) {
		case []map[string]any:
			for _, e := range xs {
				elems = append(elems, toTFValue(t, tt.ElementType, e))
			}
		case []string:
			for _, e := range xs {
				elems = append(elems, toTFValue(t, tt.ElementType, e))
			}
		default:
			t.Fatalf("want a slice for %s, got %T", typ, v)
		}
		return tftypes.NewValue(tt, elems)
	}
	switch {
	case typ.Is(tftypes.String):
		return tftypes.NewValue(tftypes.String, v.(string))
	case typ.Is(tftypes.Bool):
		return tftypes.NewValue(tftypes.Bool, v.(bool))
	case typ.Is(tftypes.Number):
		return tftypes.NewValue(tftypes.Number, big.NewFloat(float64(v.(int))))
	}
	t.Fatalf("unsupported type %s", typ)
	return tftypes.Value{}
}

func (h *protoHarness) dynamic(s *tfprotov6.Schema, v tftypes.Value) *tfprotov6.DynamicValue {
	h.t.Helper()
	dv, err := tfprotov6.NewDynamicValue(s.ValueType(), v)
	if err != nil {
		h.t.Fatal(err)
	}
	return &dv
}

func (h *protoHarness) decode(s *tfprotov6.Schema, dv *tfprotov6.DynamicValue) tftypes.Value {
	h.t.Helper()
	if dv == nil {
		return tftypes.NewValue(s.ValueType(), nil)
	}
	v, err := dv.Unmarshal(s.ValueType())
	if err != nil {
		h.t.Fatal(err)
	}
	return v
}

// proposedNew is Terraform's proposed new state: the configuration, with
// the prior value for computed attributes the configuration leaves null.
func proposedNew(attrs []*tfprotov6.SchemaAttribute, typ tftypes.Object, prior, config tftypes.Value) tftypes.Value {
	if config.IsNull() || !config.IsKnown() {
		return config
	}
	var priorAttrs, configAttrs map[string]tftypes.Value
	_ = config.As(&configAttrs)
	if !prior.IsNull() && prior.IsKnown() {
		_ = prior.As(&priorAttrs)
	}
	out := map[string]tftypes.Value{}
	for _, a := range attrs {
		cv := configAttrs[a.Name]
		pv, ok := priorAttrs[a.Name]
		if !ok {
			pv = tftypes.NewValue(typ.AttributeTypes[a.Name], nil)
		}
		switch {
		case cv.IsNull() && a.Computed:
			out[a.Name] = pv
		case a.NestedType != nil && cv.IsKnown() && !cv.IsNull():
			listType := typ.AttributeTypes[a.Name].(tftypes.List)
			elemType := listType.ElementType.(tftypes.Object)
			var cElems, pElems []tftypes.Value
			_ = cv.As(&cElems)
			if !pv.IsNull() && pv.IsKnown() {
				_ = pv.As(&pElems)
			}
			elems := make([]tftypes.Value, len(cElems))
			for i, ce := range cElems {
				pe := tftypes.NewValue(elemType, nil)
				if i < len(pElems) {
					pe = pElems[i]
				}
				elems[i] = proposedNew(a.NestedType.Attributes, elemType, pe, ce)
			}
			out[a.Name] = tftypes.NewValue(listType, elems)
		default:
			out[a.Name] = cv
		}
	}
	return tftypes.NewValue(typ, out)
}

// assertConsistent fails when the new state differs from a known planned
// value, which Terraform reports as an inconsistent result after apply.
func assertConsistent(t *testing.T, planned, got tftypes.Value) {
	t.Helper()
	_ = tftypes.Walk(planned, func(p *tftypes.AttributePath, v tftypes.Value) (bool, error) {
		if !v.IsFullyKnown() && !v.IsKnown() {
			return false, nil
		}
		if v.IsFullyKnown() {
			raw, _, err := tftypes.WalkAttributePath(got, p)
			gv, ok := raw.(tftypes.Value)
			if err != nil || !ok || !gv.Equal(v) {
				t.Errorf("inconsistent result after apply at %s: planned %s, got %v", p, v, raw)
			}
			return false, nil
		}
		return true, nil
	})
}

// protoResource is one resource instance and its state across steps.
type protoResource struct {
	h        *protoHarness
	typeName string
	schema   *tfprotov6.Schema
	state    tftypes.Value
	private  []byte
	// tainted is set, as Terraform does, when a create failed after the
	// provider returned state: the next apply replaces the resource.
	tainted bool
}

func (h *protoHarness) resource(typeName string) *protoResource {
	h.t.Helper()
	s, ok := h.resources[typeName]
	if !ok {
		h.t.Fatalf("no resource %s", typeName)
	}
	return &protoResource{h: h, typeName: typeName, schema: s, state: tftypes.NewValue(s.ValueType(), nil)}
}

func (r *protoResource) config(attrs map[string]any) tftypes.Value {
	return r.h.value(r.schema, attrs)
}

// validate returns the diagnostics of the configuration checks.
func (r *protoResource) validate(attrs map[string]any) []*tfprotov6.Diagnostic {
	r.h.t.Helper()
	resp, err := r.h.srv.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: r.typeName,
		Config:   r.h.dynamic(r.schema, r.config(attrs)),
	})
	if err != nil {
		r.h.t.Fatal(err)
	}
	return resp.Diagnostics
}

// refresh reads the resource, as Terraform does before every plan.
func (r *protoResource) refresh() []*tfprotov6.Diagnostic {
	r.h.t.Helper()
	if r.state.IsNull() {
		return nil
	}
	resp, err := r.h.srv.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName:     r.typeName,
		CurrentState: r.h.dynamic(r.schema, r.state),
		Private:      r.private,
	})
	if err != nil {
		r.h.t.Fatal(err)
	}
	if !hasErrorDiag(resp.Diagnostics) {
		r.state = r.h.decode(r.schema, resp.NewState)
		r.private = resp.Private
	}
	return resp.Diagnostics
}

type protoPlan struct {
	planned         tftypes.Value
	private         []byte
	requiresReplace []*tftypes.AttributePath
	// replace is set for a tainted resource.
	replace bool
	diags   []*tfprotov6.Diagnostic
}

// noop reports whether the plan changes nothing.
func (p protoPlan) noop(prior tftypes.Value) bool {
	return !p.replace && p.planned.Equal(prior)
}

func (r *protoResource) plan(attrs map[string]any) protoPlan {
	r.h.t.Helper()
	cfg := r.config(attrs)
	if d := r.validate(attrs); hasErrorDiag(d) {
		return protoPlan{diags: d}
	}
	proposed := proposedNew(r.schema.Block.Attributes, r.schema.ValueType().(tftypes.Object), r.state, cfg)
	resp, err := r.h.srv.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         r.typeName,
		PriorState:       r.h.dynamic(r.schema, r.state),
		ProposedNewState: r.h.dynamic(r.schema, proposed),
		Config:           r.h.dynamic(r.schema, cfg),
		PriorPrivate:     r.private,
	})
	if err != nil {
		r.h.t.Fatal(err)
	}
	p := protoPlan{private: resp.PlannedPrivate, requiresReplace: resp.RequiresReplace, replace: r.tainted, diags: resp.Diagnostics}
	if !hasErrorDiag(resp.Diagnostics) {
		p.planned = r.h.decode(r.schema, resp.PlannedState)
	}
	return p
}

// apply refreshes, plans and applies attrs, like terraform apply, and
// returns the diagnostics. A plan that changes nothing is not applied.
func (r *protoResource) apply(attrs map[string]any) []*tfprotov6.Diagnostic {
	r.h.t.Helper()
	if d := r.refresh(); hasErrorDiag(d) {
		return d
	}
	p := r.plan(attrs)
	if hasErrorDiag(p.diags) {
		return p.diags
	}
	if p.noop(r.state) {
		return p.diags
	}
	if (p.replace || len(p.requiresReplace) > 0) && !r.state.IsNull() {
		if d := r.destroy(); hasErrorDiag(d) {
			return d
		}
		p = r.plan(attrs)
		if hasErrorDiag(p.diags) {
			return p.diags
		}
	}
	return r.applyPlan(attrs, p)
}

// applyPlan applies a plan made earlier, like terraform apply with a saved
// plan: nothing is refreshed first.
func (r *protoResource) applyPlan(attrs map[string]any, p protoPlan) []*tfprotov6.Diagnostic {
	r.h.t.Helper()
	resp, err := r.h.srv.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       r.typeName,
		PriorState:     r.h.dynamic(r.schema, r.state),
		PlannedState:   r.h.dynamic(r.schema, p.planned),
		Config:         r.h.dynamic(r.schema, r.config(attrs)),
		PlannedPrivate: p.private,
	})
	if err != nil {
		r.h.t.Fatal(err)
	}
	// Terraform keeps what the provider returns, errors or not, and taints
	// what a failed create returns.
	creating := r.state.IsNull()
	r.state = r.h.decode(r.schema, resp.NewState)
	r.private = resp.Private
	r.tainted = creating && hasErrorDiag(resp.Diagnostics) && !r.state.IsNull()
	if !hasErrorDiag(resp.Diagnostics) {
		assertConsistent(r.h.t, p.planned, r.state)
	}
	return append(p.diags, resp.Diagnostics...)
}

// mustApply applies attrs, fails on an error, and checks that the next plan
// is empty.
func (r *protoResource) mustApply(attrs map[string]any) {
	r.h.t.Helper()
	requireNoDiags(r.h.t, "apply "+r.typeName, r.apply(attrs))
	r.requireEmptyPlan(attrs)
}

// requireEmptyPlan refreshes and fails unless the plan changes nothing.
func (r *protoResource) requireEmptyPlan(attrs map[string]any) {
	r.h.t.Helper()
	requireNoDiags(r.h.t, "refresh "+r.typeName, r.refresh())
	p := r.plan(attrs)
	requireNoDiags(r.h.t, "plan "+r.typeName, p.diags)
	if !p.noop(r.state) {
		r.h.t.Fatalf("plan is not empty:\nstate:   %s\nplanned: %s", r.state, p.planned)
	}
}

// requirePlannedChange refreshes and fails if the plan changes nothing.
func (r *protoResource) requirePlannedChange(attrs map[string]any) protoPlan {
	r.h.t.Helper()
	requireNoDiags(r.h.t, "refresh "+r.typeName, r.refresh())
	p := r.plan(attrs)
	requireNoDiags(r.h.t, "plan "+r.typeName, p.diags)
	if p.noop(r.state) {
		r.h.t.Fatalf("plan is empty, want a change; state: %s", r.state)
	}
	return p
}

func (r *protoResource) destroy() []*tfprotov6.Diagnostic {
	r.h.t.Helper()
	resp, err := r.h.srv.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       r.typeName,
		PriorState:     r.h.dynamic(r.schema, r.state),
		PlannedState:   r.h.dynamic(r.schema, tftypes.NewValue(r.schema.ValueType(), nil)),
		Config:         r.h.dynamic(r.schema, tftypes.NewValue(r.schema.ValueType(), nil)),
		PlannedPrivate: r.private,
	})
	if err != nil {
		r.h.t.Fatal(err)
	}
	if !hasErrorDiag(resp.Diagnostics) {
		r.state = tftypes.NewValue(r.schema.ValueType(), nil)
		r.private = nil
		r.tainted = false
	}
	return resp.Diagnostics
}

// importID imports id into a fresh instance, then refreshes it, like
// terraform import.
func (r *protoResource) importID(id string) []*tfprotov6.Diagnostic {
	r.h.t.Helper()
	resp, err := r.h.srv.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: r.typeName, ID: id})
	if err != nil {
		r.h.t.Fatal(err)
	}
	if hasErrorDiag(resp.Diagnostics) {
		return resp.Diagnostics
	}
	r.state = r.h.decode(r.schema, resp.ImportedResources[0].State)
	r.private = resp.ImportedResources[0].Private
	return r.refresh()
}

// get returns the state value at a path such as "steps.1.config".
func (r *protoResource) get(attrPath string) tftypes.Value {
	r.h.t.Helper()
	return getPath(r.h.t, r.state, attrPath)
}

func getPath(t *testing.T, v tftypes.Value, attrPath string) tftypes.Value {
	t.Helper()
	p := tftypes.NewAttributePath()
	for _, step := range strings.Split(attrPath, ".") {
		var i int
		if _, err := fmt.Sscan(step, &i); err == nil {
			p = p.WithElementKeyInt(i)
		} else {
			p = p.WithAttributeName(step)
		}
	}
	raw, _, err := tftypes.WalkAttributePath(v, p)
	if err != nil {
		t.Fatalf("no value at %s: %v", attrPath, err)
	}
	return raw.(tftypes.Value)
}

func (r *protoResource) str(attrPath string) string {
	r.h.t.Helper()
	v := r.get(attrPath)
	if v.IsNull() {
		return "<null>"
	}
	var s string
	if err := v.As(&s); err != nil {
		r.h.t.Fatalf("%s is not a string: %v", attrPath, err)
	}
	return s
}

func (r *protoResource) boolean(attrPath string) bool {
	r.h.t.Helper()
	var b bool
	if err := r.get(attrPath).As(&b); err != nil {
		r.h.t.Fatalf("%s is not a bool: %v", attrPath, err)
	}
	return b
}

// readTopicDataSource reads smtpfast_topic with attrs as its configuration.
func (h *protoHarness) readTopicDataSource(attrs map[string]any) (tftypes.Value, []*tfprotov6.Diagnostic) {
	h.t.Helper()
	const typeName = "smtpfast_topic"
	s := h.dataSources[typeName]
	cfg := h.value(s, attrs)
	vresp, err := h.srv.ValidateDataResourceConfig(context.Background(), &tfprotov6.ValidateDataResourceConfigRequest{TypeName: typeName, Config: h.dynamic(s, cfg)})
	if err != nil {
		h.t.Fatal(err)
	}
	if hasErrorDiag(vresp.Diagnostics) {
		return tftypes.Value{}, vresp.Diagnostics
	}
	resp, err := h.srv.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{TypeName: typeName, Config: h.dynamic(s, cfg)})
	if err != nil {
		h.t.Fatal(err)
	}
	if hasErrorDiag(resp.Diagnostics) {
		return tftypes.Value{}, resp.Diagnostics
	}
	return h.decode(s, resp.State), resp.Diagnostics
}

func requireErrorContaining(t *testing.T, diags []*tfprotov6.Diagnostic, want string) {
	t.Helper()
	if !hasErrorDiag(diags) {
		t.Fatalf("want an error containing %q, got none: %s", want, diagText(diags))
	}
	if !strings.Contains(diagText(diags), want) {
		t.Fatalf("want an error containing %q, got:\n%s", want, diagText(diags))
	}
}
