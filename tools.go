package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const defaultVersion = "v60"

// errMissingAPIKey is returned when a tool call carries no API key. It
// must only reference header-based authentication.
const errMissingAPIKey = "Missing API key. Send it in the X-API-KEY header or as a Bearer token in the Authorization header. Get a key at https://platform.zip.tax"

// extractAPIKey retrieves the ZipTax API key from (in priority order):
//  1. The X-API-KEY request header (also populated by the legacy ?key=
//     URL parameter fallback middleware)
//  2. The Authorization request header (with or without "Bearer " prefix)
func extractAPIKey(request mcp.CallToolRequest) string {
	if key := request.Header.Get("X-API-KEY"); key != "" {
		return key
	}
	if auth := request.Header.Get("Authorization"); auth != "" {
		// The auth scheme is case-insensitive per RFC 7235, so accept
		// "Bearer", "bearer", "BEARER", etc.
		const bearerPrefix = "Bearer "
		if len(auth) >= len(bearerPrefix) && strings.EqualFold(auth[:len(bearerPrefix)], bearerPrefix) {
			auth = auth[len(bearerPrefix):]
		}
		return strings.TrimSpace(auth)
	}
	return ""
}

// formatResponse pretty-prints a JSON API response. Any other body, such
// as the XML the API returns for format=xml, is returned unchanged.
func formatResponse(body json.RawMessage) string {
	formatted, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return string(body)
	}
	return string(formatted)
}

// RegisterTools registers all MCP tools on the given server.
func RegisterTools(s *server.MCPServer, client *ZipTaxClient) {
	s.AddTool(lookupTaxRateTool(), lookupTaxRateHandler(client))
	s.AddTool(getAccountMetricsTool(), getAccountMetricsHandler(client))
}

// --- lookup_tax_rate ---

func lookupTaxRateTool() mcp.Tool {
	tool := mcp.NewTool(
		"lookup_tax_rate",
		mcp.WithTitleAnnotation("Look Up Sales Tax Rate"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
		mcp.WithDescription(
			"Look up sales and use tax rates for a US or Canadian location. "+
				"Provide a full street address for door-level accuracy, or a lat/lng pair for a geographic point lookup. "+
				"Returns tax rates broken down by jurisdiction (state, county, city, district). "+
				"Each call counts as one billable API call on the API key that makes it, the same as calling the Ziptax API directly. "+
				"Within a task, reuse a result instead of repeating the same lookup. "+
				"Requires a valid ZipTax API key sent in the X-API-KEY header or Authorization header. "+
				"Get a key at https://platform.zip.tax"),
		mcp.WithString("postalcode",
			mcp.Description("US ZIP code (5-digit) or Canadian postal code. Least precise option: returns every rate overlapping the ZIP rather than one authoritative rate, with no adjustment for unincorporated areas. Use only when no address or lat/lng is available"),
		),
		mcp.WithString("address",
			mcp.Description("Full street address for door-level geocoded lookup. Preferred input"),
		),
		mcp.WithString("state",
			mcp.Description("Two-letter US state or Canadian province code (e.g., CA, ON)"),
		),
		mcp.WithString("city",
			mcp.Description("City name"),
		),
		mcp.WithString("county",
			mcp.Description("County name"),
		),
		mcp.WithString("country_code",
			mcp.Description("Country code: USA (default), CAN for Canada, or a US territory code (PRI, ASM, GUM, MNP, VIR). US and CA are also accepted. CA requires a Pro or Enterprise plan"),
		),
		mcp.WithString("lat",
			mcp.Description("Latitude for coordinate-based lookup. Same door-level precision as an address"),
		),
		mcp.WithString("lng",
			mcp.Description("Longitude for coordinate-based lookup. Same door-level precision as an address"),
		),
		mcp.WithString("historical",
			mcp.Description("Historical period in YYYYMM format (e.g., 202601 for January 2026); lookback is limited to the past 12 months. Requires a Pro or Enterprise plan"),
		),
		mcp.WithString("adjustment",
			mcp.Description("Set to 'auto' to enable state-specific unincorporated area adjustments"),
		),
		mcp.WithString("taxability_code",
			mcp.Description("Product taxability code (TIC) for product-specific tax rules. Requires a Pro or Enterprise plan"),
		),
		mcp.WithString("sat_item_total",
			mcp.Description("Item total for Tennessee Single Article Tax calculation"),
		),
		mcp.WithString("format",
			mcp.Description("Response format: 'json' (default) or 'xml'"),
		),
	)

	// Callers must provide a jurisdiction-accurate location: a street
	// address or a lat/lng pair. (Postal-code-only lookups still work
	// for backward compatibility but are not advertised, since a postal
	// code is not accurate to a single jurisdiction.) The structured
	// ToolInputSchema type cannot express anyOf, so convert the built
	// schema to a raw JSON schema and add the constraint there. mcp-go
	// marshals RawInputSchema in place of InputSchema, and errors if
	// both are set.
	schemaJSON, err := json.Marshal(tool.InputSchema)
	if err != nil {
		panic(fmt.Sprintf("marshaling lookup_tax_rate input schema: %v", err))
	}
	var schema map[string]any
	if err := json.Unmarshal(schemaJSON, &schema); err != nil {
		panic(fmt.Sprintf("unmarshaling lookup_tax_rate input schema: %v", err))
	}
	schema["anyOf"] = []any{
		map[string]any{"required": []string{"address"}},
		map[string]any{"required": []string{"lat", "lng"}},
	}
	rawSchema, err := json.Marshal(schema)
	if err != nil {
		panic(fmt.Sprintf("marshaling lookup_tax_rate raw input schema: %v", err))
	}
	tool.InputSchema = mcp.ToolInputSchema{}
	tool.RawInputSchema = rawSchema

	return tool
}

// numericParams are the lookup_tax_rate parameters a client may send as
// JSON numbers even though the schema declares strings. Identifiers such
// as postalcode and taxability_code must be strings, since a number
// drops leading zeros.
var numericParams = map[string]bool{
	"lat": true, "lng": true, "historical": true, "sat_item_total": true,
}

// stringArg returns the named tool argument as a string, or "" when it is
// absent or null. A number is converted for numericParams; any other
// non-string value is an error rather than being silently dropped.
func stringArg(args map[string]any, name string) (string, error) {
	switch v := args[name].(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case float64:
		if numericParams[name] {
			return strconv.FormatFloat(v, 'f', -1, 64), nil
		}
	}
	if numericParams[name] {
		return "", fmt.Errorf("%s must be a string or number", name)
	}
	return "", fmt.Errorf("%s must be a string", name)
}

// apiParamNames maps the lookup_tax_rate arguments whose v60 query
// parameter has a different name. v60 matches parameter names
// case-insensitively but not across underscores, so sending these under
// their MCP names would get them ignored (ZIP-2032). Every other
// argument is sent under its own name.
var apiParamNames = map[string]string{
	"country_code":    "countryCode",
	"taxability_code": "taxabilityCode",
}

// apiCountryCode converts a country_code argument to the code v60 routes
// on. v60 takes ISO 3166-1 alpha-3 codes, which the schema documents; it
// also accepts US and CA, the values it documented before, so those two
// become USA and CAN. Any other value, such as USA, CAN or a US territory
// code like PRI, is passed through uppercased.
func apiCountryCode(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	switch code {
	case "US":
		return "USA"
	case "CA":
		return "CAN"
	}
	return code
}

func lookupTaxRateHandler(client *ZipTaxClient) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		apiKey := extractAPIKey(request)
		if apiKey == "" {
			return mcp.NewToolResultError(errMissingAPIKey), nil
		}

		args := request.GetArguments()
		// params is keyed by v60 query parameter name.
		params := make(map[string]string)
		paramNames := []string{
			"postalcode", "address", "state", "city", "county",
			"country_code", "lat", "lng", "historical", "adjustment",
			"taxability_code", "sat_item_total", "format",
		}
		for _, name := range paramNames {
			v, err := stringArg(args, name)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			if v == "" {
				continue
			}
			if name == "country_code" {
				v = apiCountryCode(v)
			}
			apiName := name
			if mapped, ok := apiParamNames[name]; ok {
				apiName = mapped
			}
			params[apiName] = v
		}

		if params["postalcode"] == "" && params["address"] == "" && (params["lat"] == "" || params["lng"] == "") {
			return mcp.NewToolResultError("Provide a location: a full street address, or both lat and lng"), nil
		}

		result, err := client.LookupTax(apiKey, defaultVersion, params)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("ZipTax API error: %v", err)), nil
		}

		return mcp.NewToolResultText(formatResponse(result)), nil
	}
}

// --- get_account_metrics ---

func getAccountMetricsTool() mcp.Tool {
	return mcp.NewTool(
		"get_account_metrics",
		mcp.WithTitleAnnotation("Get Account Usage Metrics"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
		mcp.WithDescription(
			"Get account usage metrics and quota information for the authenticated ZipTax account. "+
				"Returns current request counts, limits, and entitlements. "+
				"This call is free and doesn't count toward billable API calls. "+
				"Use it to check usage before bulk or repeated lookups. "+
				"Requires a valid ZipTax API key sent in the X-API-KEY header or Authorization header. "+
				"Get a key at https://platform.zip.tax"),
	)
}

func getAccountMetricsHandler(client *ZipTaxClient) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		apiKey := extractAPIKey(request)
		if apiKey == "" {
			return mcp.NewToolResultError(errMissingAPIKey), nil
		}

		result, err := client.GetAccountMetrics(apiKey, defaultVersion)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("ZipTax API error: %v", err)), nil
		}

		return mcp.NewToolResultText(formatResponse(result)), nil
	}
}
