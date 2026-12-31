/**
 * Anona Compute extras on top of the E2B SDK.
 *
 * The stock `e2b` package already works with `E2B_DOMAIN=compute.anonalabs.com`
 * and `E2B_API_KEY`. This package adds `configure()`, a `Sandbox` subclass that
 * defaults to the Anona domain, live view tokens, SSH certificates, idle pause,
 * preview links, public ports and rename,
 * and waits for capacity on `create` and `connect` while the fleet is full.
 * A plan limit (`PlanLimitError`, waiting does not clear it) is told apart
 * from a rate limit (`RateLimitedError`, retry after `retryAfter` seconds).
 */
export {
  DEFAULT_PREVIEW_TTL,
  MAX_PREVIEW_TTL,
  MIN_PREVIEW_TTL,
  RESERVED_PORTS,
  type PreviewLink,
  type PreviewLinkOpts,
  type SandboxAccess,
} from "./access.js";
export { ANONA_NETWORK_KEYS, E2B_NETWORK_KEYS, type AnonaIngressUpdate, type AnonaNetworkUpdate } from "./network.js";
export {
  CAPACITY_WAIT_ENV,
  DEFAULT_FORK_WAIT_FOR_CAPACITY_MS,
  DEFAULT_WAIT_FOR_CAPACITY_MS,
  type CapacityWaitInfo,
  type CapacityWaitOpts,
  type OnCapacityWait,
} from "./capacity.js";
export {
  ENV_MAP,
  AnonaCredentialError,
  DEFAULT_API_URL,
  DEFAULT_DOMAIN,
  DOMAIN_ENV,
  anonaDefaults,
  applyEnv,
  configure,
  type ConfigureOpts,
} from "./config.js";
export {
  PLAN_LIMIT_EXCEEDED,
  PlanLimitAuthenticationError,
  PlanLimitError,
  PlanLimitRateLimitError,
  PlanLimitSandboxError,
  RATE_LIMITED,
  RateLimitedError,
  type LimitErrorDetails,
} from "./errors.js";
export {
  Help,
  askForHelp,
  type AskForHelpOpts,
  type HelpRequest,
  type HelpStatus,
} from "./help.js";
export { IdlePause, MAX_IDLE_PAUSE_MINUTES } from "./idle.js";
export {
  CHANNELS,
  Live,
  MAX_TTL,
  MIN_TTL,
  SCOPES,
  ViewerToken,
  type ViewerChannel,
  type ViewerScope,
  type ViewerTokenClaims,
  type ViewerTokenOpts,
} from "./live.js";
// Runners (./runners.ts) is hidden until launch and so not exported from the package root; the
// module is complete. To launch, export runners and its types (Installation, InstallationList,
// ListJobsOpts, RunnerJob, RunnerJobPage, RunnerJobStatus) from "./runners.js" here again.
export { ROLLBACK_TIMEOUT_MS, type RollbackOpts, type RollbackResult } from "./rollback.js";
export { Sandbox, type AnonaSandboxConnectOpts, type AnonaSandboxForkOpts, type AnonaSandboxOpts } from "./sandbox.js";
export { SIZES, SIZE_METADATA_KEY, parseSize, withSize, type SandboxSize } from "./size.js";
export {
  TAILSCALE_IP_METADATA_KEY,
  TAILSCALE_METADATA_KEY,
  TAILSCALE_STATE_METADATA_KEY,
  tailscaleStatus,
  withTailscale,
  type TailscaleStatus,
} from "./tailscale.js";
export { Ssh, type SshCertificate, type SshConfigOpts } from "./ssh.js";

/** @deprecated E2B deprecates `E2B_API_URL`; set `E2B_DOMAIN` instead (decision X-5). */
export const API_URL_ENV = "E2B_API_URL";
