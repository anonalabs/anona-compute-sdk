/**
 * Anona Compute extras on top of the E2B SDK.
 *
 * The stock `e2b` package already works with `E2B_DOMAIN=compute.anonalabs.com`
 * and `E2B_API_KEY`. This package adds `configure()`, a `Sandbox` subclass that
 * defaults to the Anona domain, live view tokens, SSH certificates and idle pause,
 * and waits for capacity on `create` and `connect` while the fleet is full.
 */
export {
  CAPACITY_WAIT_ENV,
  DEFAULT_WAIT_FOR_CAPACITY_MS,
  type CapacityWaitInfo,
  type CapacityWaitOpts,
  type OnCapacityWait,
} from "./capacity.js";
export {
  ENV_MAP,
  DEFAULT_API_URL,
  DEFAULT_DOMAIN,
  DOMAIN_ENV,
  anonaDefaults,
  applyEnv,
  configure,
  type ConfigureOpts,
} from "./config.js";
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
export { Sandbox, type AnonaSandboxConnectOpts, type AnonaSandboxOpts } from "./sandbox.js";
export { SIZES, SIZE_METADATA_KEY, parseSize, withSize, type SandboxSize } from "./size.js";
export {
  INTERRUPTION_METADATA_KEY,
  INTERRUPTION_SINCE_METADATA_KEY,
  INTERRUPT_AT_METADATA_KEY,
  SPOT_METADATA_KEY,
  interruption,
  isSpot,
  withSpot,
  type Interruption,
  type InterruptionLevel,
  type MetadataSource,
} from "./spot.js";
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
