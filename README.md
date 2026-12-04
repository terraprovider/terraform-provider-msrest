# terraform-provider-msrest

Generic Terraform/OpenTofu provider for Microsoft REST APIs that Microsoft Graph does not cover, such as the Planner tenant settings (`tasks.office.com`) or the self-service purchase policies (`licensing.m365.microsoft.com`).

It authenticates against Entra ID and requests a token for each API's own audience. Authentication is configured the same way as in the other TerraProvider providers ([exo](https://github.com/terraprovider/terraform-provider-exo), teams, spo): the attributes and `ARM_*`/`AZURE_*` environment variables match the `azuread`/`azurerm` providers. The auth code comes from [tf-msadmin](https://github.com/terraprovider/tf-msadmin) and [go-msadmin](https://github.com/terraprovider/go-msadmin).

## Authentication

| Method | Settings |
| --- | --- |
| Client secret | `tenant_id`, `client_id`, `client_secret` (or `ARM_TENANT_ID`, `ARM_CLIENT_ID`, `ARM_CLIENT_SECRET`) |
| Federated identity credential (OIDC) | `use_oidc = true` plus the pipeline's token source: GitHub Actions (`ACTIONS_ID_TOKEN_REQUEST_URL`/`_TOKEN`), Azure DevOps (`ado_pipeline_service_connection_id`), a token (`oidc_token`) or a token file (`oidc_token_file_path`, `AZURE_FEDERATED_TOKEN_FILE`) |
| Client certificate | `client_certificate` or `client_certificate_path`, `client_certificate_password` |
| Azure CLI | `use_cli = true` |
| Managed identity | `use_msi = true` |
| Pre-acquired token | `access_token` (or `MSREST_ACCESS_TOKEN`). It is sent as is, so use one provider alias per token audience. |

## `msrest_update_resource` resource

Manages a subset of the properties of an object that already exists, reading it with `GET` and writing it with `PATCH`, `PUT` or `POST`. It is meant for settings objects that always exist. It works like [`msgraph_update_resource`](https://registry.terraform.io/providers/microsoft/msgraph/latest/docs/resources/update_resource) of the msgraph provider, with the same attribute names, for APIs other than Microsoft Graph.

```hcl
resource "msrest_update_resource" "planner" {
  url     = "https://tasks.office.com/taskAPI/tenantAdminSettings/Settings"
  headers = { "OData-Version" = "4.0;NetFx" }
  body    = { allowCalendarSharing = false }
}

resource "msrest_update_resource" "copilot_self_service_purchase" {
  url           = "https://licensing.m365.microsoft.com/v1/policies/AllowSelfServicePurchase/products/CFQ7TTC0MM8R"
  scope         = "aeb86249-8ea3-49e2-900b-54cc8e308f85/.default"
  update_method = "PUT"
  body          = { policyValue = "Disabled" }
}
```

| Attribute | |
| --- | --- |
| `url` | Required. Where `body` is written, and read from unless `read_url` is set. Changing it replaces the resource. |
| `body` | Required. The properties to set, as an HCL object; it is sent as JSON. Not a string: write `body = { ... }`, not `body = jsonencode({ ... })`. For a JSON document from a file, use `jsondecode()`. |
| `update_method` | `PATCH` (default), `PUT` or `POST`. |
| `scope` | Token scope, for example `https://tasks.office.com/.default` or `<application id>/.default`. Defaults to `https://<host of the URL>/.default`, which only works if that host is an App ID URI of the API (true for Planner, not for licensing). |
| `headers` | Extra request headers. |
| `read_url` | Read from a different URL. |
| `delete_method`, `delete_body` | Request sent on destroy, for example to restore a default. Without `delete_body` the request has no body. Without `delete_method`, destroy only removes the resource from the state. |
| `read_after_write_timeout` | Seconds to keep reading after a write until the API returns the written values (default `120`, `0` = read once). |
| `response_export_values` | Values of the response to put into `output`: name = [JMESPath](https://jmespath.org/) query, `@` for the whole response, for example `{ all = "@", name = "productName" }`. |
| `concurrency` | Name of a concurrency group: resources in the same group write one at a time, for APIs that reject parallel writes, for example `"m365-licensing"`. Changing it writes nothing. |
| `output` | Computed. The values selected by `response_export_values` from the last read, as an HCL object (`msrest_update_resource.x.output.name`). An empty object when `response_export_values` is not set. |

How it behaves:

- **Only the properties in `body` are managed.** Each refresh reads the object and compares just those properties, by value: key order and number formatting are ignored, and keys match case-insensitively. A change made outside of Terraform shows up as a diff on `body`, and the next apply writes the value again. Other properties of the object are ignored.
- **A property the API does not return** is treated as write-only and never shows drift. After a write, the provider warns about such properties, so a misspelled name gets noticed.
- **Eventual consistency.** After a write, the provider keeps reading until the API returns the written values, so the next plan does not show stale drift. Planner, for example, takes about 30 s. If the values do not show up within `read_after_write_timeout`, the apply still succeeds with a warning.
- **Import.** `tofu import msrest_update_resource.planner https://tasks.office.com/taskAPI/tenantAdminSettings/Settings`. The first plan after the import writes `body` once.
- Throttling (429, honouring `Retry-After`) and transient 5xx errors are retried with backoff (up to 8 attempts). The Planner Tasks API throttles after a few reads within seconds.
- **Parallel writes.** The licensing API keeps the self-service purchase policies of a tenant in one document and answers parallel writes with 412 Precondition Failed, without writing anything. Put such resources into one `concurrency` group: their write requests (including retries, and the `delete_method` request) then run one at a time. The reads after a write are not serialized, so the next resource writes while the previous one propagates. The group holds within one provider process, that is, one provider configuration of one run. For writes from elsewhere, a 412 is retried with randomised backoff (up to 10 attempts) when the request carried no precondition of its own (`If-Match`, `If-None-Match`, `If-Unmodified-Since`); with one, the 412 is returned as an error.
- A 404 on read removes the resource from the state. For APIs that answer a missing object differently, see [Error rules](#error-rules).
- Numbers are sent as written: integers without exponent (`2000000`, not `2e+06`).

## `msrest_resource` data source

Reads a URL with `GET` and exports values of the response to `output`, like the [`msgraph_resource`](https://registry.terraform.io/providers/microsoft/msgraph/latest/docs/data-sources/resource) data source. Use it to check settings with a read-only identity or to look up IDs.

```hcl
data "msrest_resource" "planner" {
  url = "https://tasks.office.com/taskAPI/tenantAdminSettings/Settings"

  response_export_values = { sharing = "allowCalendarSharing" }
}

output "planner_calendar_sharing" {
  value = data.msrest_resource.planner.output.sharing
}
```

Attributes: `url` (required), `scope`, `headers`, `response_export_values` and `output`, as for the resource. A missing object (404, or an error that an error rule maps to `remove_from_state`) is an error.

## Error rules

Some APIs answer a missing object with something other than HTTP 404. `error_rules` in the provider block says, per URL and error, what a read does instead of failing:

```hcl
provider "msrest" {
  error_rules = [
    {
      # The licensing API answers a product it no longer offers with 400 ProductNotSupported.
      url        = "^https://licensing\\.m365\\.microsoft\\.com/v1/policies/AllowSelfServicePurchase/products/"
      error_code = "ProductNotSupported"
      action     = "remove_from_state"
    },
  ]
}
```

- `url` is a regular expression matched against the read URL; `error_code` (`error.code`, `errorCode` or `code` of the response) and `http_status` narrow the rule, at least one of them is required. The first matching rule applies.
- `action = "remove_from_state"` treats the error like a 404: the resource is removed from the state, and the next plan creates it again if the configuration still has it. `action = "ignore"` keeps the values in the state and warns.
- Rules apply to reads only (refresh, the read after a write, the data source). A failed write stays an error.
- They are provider settings and not resource attributes because a refresh only sees the stored state: a rule added to the configuration applies to instances already in the state, too.

## Known APIs

| Setting | URL | Method | Scope | App role (write / read) |
| --- | --- | --- | --- | --- |
| Planner tenant settings | `https://tasks.office.com/taskAPI/tenantAdminSettings/Settings` | `PATCH` | `https://tasks.office.com/.default` (default) | `OrgSettings-Planner.ReadWrite.All` / `OrgSettings-Planner.Read.All` on ProjectWorkManagement (`09abbdfd-ed23-44ee-a2d9-a627aa1c90f3`) |
| Self-service purchase, per product | `https://licensing.m365.microsoft.com/v1/policies/AllowSelfServicePurchase/products/{productId}` | `PUT` | `aeb86249-8ea3-49e2-900b-54cc8e308f85/.default` | `Policy.ReadWrite.AllowSelfServicePurchase` / `Policy.Read.AllowSelfServicePurchase` on M365 License Manager (`aeb86249-8ea3-49e2-900b-54cc8e308f85`) |

`policyValue` is `Enabled`, `Disabled` or `OnlyTrialsWithoutPaymentMethod`. `GET .../products` lists all products of the tenant; the catalog differs per tenant. A product ID the tenant does not have returns HTTP 400 with `errorCode` `ProductNotSupported` (not 404). A product can also disappear later, when Microsoft retires it, and then answers the same way: add the [error rule](#error-rules) for it, or every refresh of that product fails.

## Development

```bash
go build ./...
go vet ./...
gofmt -l .
# Unit and mock-API tests. They need terraform or tofu; with OpenTofu:
TF_ACC_TERRAFORM_PATH=$(which tofu) TF_ACC_PROVIDER_HOST=registry.opentofu.org go test -race ./...
# Registry documentation in docs/, from the schemas and examples/ (tfplugindocs).
# It needs terraform on PATH; with aqua, point aqua at the repository's config:
(cd tools && AQUA_GLOBAL_CONFIG=$PWD/../aqua/aqua.yml go generate ./...)
```

CI fails if `docs/` is out of date, so commit regenerated docs with every schema or example change.

To try a local build, point a CLI config file at the build directory:

```hcl
# dev.tofurc, used with TF_CLI_CONFIG_FILE=dev.tofurc
provider_installation {
  dev_overrides {
    "registry.opentofu.org/terraprovider/msrest" = "/path/to/terraform-provider-msrest/bin"
  }
  direct {}
}
```

### Live test

The Live test workflow (`.github/workflows/live-test.yml`) builds the provider from each pull request and each push to `main` and runs `test/live` against the toydaria test tenant. It signs in with a federated identity credential (OIDC), so it covers the `use_oidc` path. OpenTofu is pinned in `aqua/aqua.yml`, like GoReleaser. The app it uses (repository secrets `ARM_TENANT_ID`, `ARM_CLIENT_ID`, so the IDs are masked in the run logs) holds only the read roles `OrgSettings-Planner.Read.All` and `Policy.Read.AllowSelfServicePurchase`. The configuration has data sources only and checks that each request returned 2xx with a JSON body. It prints nothing from the responses, and the state is discarded with the runner. Pull requests from forks get no OIDC token and are skipped. The federated credentials use the immutable subject format the repository issues (`repo:terraprovider@177577864/terraform-provider-msrest@1461800443:ref:refs/heads/main` and `...:pull_request`), not `repo:terraprovider/terraform-provider-msrest:...`.

### Dependencies

- **Dependabot** (`.github/dependabot.yml`) opens weekly, grouped PRs for the Go modules (root and `tools/`) and the SHA-pinned GitHub Actions, including the aqua installer in `.github/actions/setup-aqua`.
- **aqua pins** (`aqua/aqua.yml`: registry, GoReleaser, OpenTofu, Terraform; and the aqua version in `.github/actions/setup-aqua`) are not covered by Dependabot. The Update aqua workflow runs weekly (Monday 06:00 UTC) and on demand (Actions > Update aqua > Run workflow). It bumps everything to the latest version, refreshes `aqua/aqua-checksums.json` and opens a PR. Because `GITHUB_TOKEN` creates that PR, no checks run on it automatically: close and reopen it to run Test and Live test, and run Build on its branch, before merging.

### Releases

Pushing a `v*` tag starts the Release workflow (`.github/workflows/release.yml`). It builds the provider with GoReleaser (version pinned in `aqua/aqua.yml`), signs the checksums with the GPG key from the `release` environment (secrets `GPG_PRIVATE_KEY`, `PASSPHRASE`) and creates a draft release. Check its assets, then publish it. The Build workflow runs the same build as a snapshot, without signing, on every push.

## License

MIT — see [LICENSE](LICENSE). Not affiliated with or endorsed by Microsoft.
