package provider

import (
	"context"
	"errors"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/terraprovider/go-msadmin/httpx"
)

// Actions of an error rule.
const (
	// actionRemoveFromState treats the error like HTTP 404: the object is gone.
	actionRemoveFromState = "remove_from_state"
	// actionIgnore keeps the values stored in the state and only warns.
	actionIgnore = "ignore"
)

var errorRuleActions = []string{actionRemoveFromState, actionIgnore}

// errorRule tells the provider how to handle an API error on a read, for the
// URLs matching URL. Some APIs answer a missing object with something other than
// 404: the licensing API answers a product it no longer offers for self-service
// purchase with HTTP 400 ProductNotSupported.
//
// The rules live in the provider configuration, not on the resource: Read only
// sees the prior state, so a resource attribute would not reach the instances
// already stored when an API starts answering this way.
type errorRule struct {
	URL    *regexp.Regexp
	Code   string // the error code of the response; empty matches any
	Status int    // the HTTP status; 0 matches any
	Action string
}

type errorRuleModel struct {
	URL        types.String `tfsdk:"url"`
	ErrorCode  types.String `tfsdk:"error_code"`
	HTTPStatus types.Int64  `tfsdk:"http_status"`
	Action     types.String `tfsdk:"action"`
}

func errorRulesAttribute() schema.Attribute {
	return schema.ListNestedAttribute{
		Optional: true,
		MarkdownDescription: "How to handle API errors when reading an object, per URL. Use it for APIs that answer a " +
			"missing object with something other than HTTP 404. The first matching rule applies. Rules only apply to " +
			"reads (refresh, the read after a write, the data source); a failed write is always an error.",
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"url": schema.StringAttribute{
					Required: true,
					MarkdownDescription: "A regular expression ([RE2 syntax](https://github.com/google/re2/wiki/Syntax)) " +
						"matched against the read URL. Anchor it with `^` to match a prefix.",
				},
				"error_code": schema.StringAttribute{
					Optional: true,
					MarkdownDescription: "The error code in the response (`error.code`, `errorCode` or `code`), " +
						"for example `ProductNotSupported`. At least one of `error_code` and `http_status` is required.",
				},
				"http_status": schema.Int64Attribute{
					Optional:            true,
					MarkdownDescription: "The HTTP status of the response, for example `400`.",
				},
				"action": schema.StringAttribute{
					Required: true,
					MarkdownDescription: "`remove_from_state`: treat the object as gone, like HTTP 404; the resource is " +
						"removed from the state. `ignore`: keep the values in the state and warn; the data source " +
						"still fails, as it has no previous values.",
					Validators: []validator.String{stringvalidator.OneOf(errorRuleActions...)},
				},
			},
		},
		Validators: []validator.List{listvalidator.SizeAtLeast(1)},
	}
}

// parseErrorRules converts the error_rules of the provider configuration.
func parseErrorRules(ctx context.Context, l types.List) ([]errorRule, diag.Diagnostics) {
	if l.IsNull() {
		return nil, nil
	}
	// An unknown value reads as "" or 0, which would turn a rule into a wildcard
	// that drops unrelated resources from the state. Rules must be static.
	if l.IsUnknown() {
		return nil, unknownRuleError(path.Root("error_rules"))
	}
	var models []errorRuleModel
	diags := l.ElementsAs(ctx, &models, false)
	if diags.HasError() {
		return nil, diags
	}
	rules := make([]errorRule, 0, len(models))
	for i, m := range models {
		p := path.Root("error_rules").AtListIndex(i)
		if m.URL.IsUnknown() || m.ErrorCode.IsUnknown() || m.HTTPStatus.IsUnknown() || m.Action.IsUnknown() {
			diags.Append(unknownRuleError(p)...)
			continue
		}
		re, err := regexp.Compile(m.URL.ValueString())
		if err != nil {
			diags.AddAttributeError(p.AtName("url"), "Invalid regular expression", err.Error())
			continue
		}
		if m.ErrorCode.ValueString() == "" && m.HTTPStatus.ValueInt64() == 0 {
			diags.AddAttributeError(p, "Incomplete error rule", "Set error_code, http_status or both.")
			continue
		}
		rules = append(rules, errorRule{
			URL:    re,
			Code:   m.ErrorCode.ValueString(),
			Status: int(m.HTTPStatus.ValueInt64()),
			Action: m.Action.ValueString(),
		})
	}
	return rules, diags
}

func unknownRuleError(p path.Path) diag.Diagnostics {
	var d diag.Diagnostics
	d.AddAttributeError(p, "Unknown error rule",
		"error_rules must be known when the provider is configured: an unknown value would match any error. "+
			"Use literal values, not attributes of resources that are not created yet.")
	return d
}

// errorAction returns the action of the first rule matching a failed read of
// rawURL, or "" when none matches or err is not an API error.
func (c *Client) errorAction(rawURL string, err error) string {
	var ae *httpx.APIError
	if !errors.As(err, &ae) {
		return ""
	}
	for _, r := range c.ErrorRules {
		if r.URL.MatchString(rawURL) &&
			(r.Code == "" || r.Code == ae.Code) &&
			(r.Status == 0 || r.Status == ae.Status) {
			return r.Action
		}
	}
	return ""
}

// ignoredError is a read error that an error rule with action "ignore" matched.
type ignoredError struct{ err error }

func (e *ignoredError) Error() string { return e.err.Error() }
func (e *ignoredError) Unwrap() error { return e.err }
