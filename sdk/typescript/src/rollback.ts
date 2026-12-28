/**
 * Rollback: put a running sandbox back to one of its own snapshots, in place.
 *
 * Gateway contract (an Anona route; E2B has no rollback):
 * `POST /sandboxes/{id}/rollback` with `{snapshotID}` (an ID or name) answers
 * `200 {sandboxID, snapshotID, status: "success"}`.
 *
 * The sandbox keeps its ID, address, preview URLs, network rules, metadata
 * and deadline. Its memory and disk become the snapshot's: files written after
 * the snapshot are gone, and processes running now are replaced by the ones
 * running then, so open commands and terminals are disconnected.
 *
 * Only a running sandbox, and only to a snapshot taken of it
 * (`sandbox.createSnapshot()`). For another sandbox's snapshot, start a new
 * sandbox from it: `Sandbox.create(snapshotId)`.
 *
 * The gateway saves the sandbox's state from just before the rollback first.
 * If the rollback fails partway, that save is kept as a snapshot and the
 * error's message names it, so nothing is lost; it is deleted when the
 * rollback succeeds.
 */
import { type ConnectionConfig, InvalidArgumentError } from "e2b";

import { postJson, type RequestOpts } from "./http.js";

/**
 * How long to wait for the answer. The gateway saves the sandbox's state first
 * and the engine then restores the snapshot, which together can take minutes
 * for a large sandbox.
 */
export const ROLLBACK_TIMEOUT_MS = 300_000;

export interface RollbackResult {
  sandboxId: string;
  snapshotId: string;
  status: string;
}

export interface RollbackOpts extends RequestOpts {
  /** Overrides `ROLLBACK_TIMEOUT_MS`. */
  requestTimeoutMs?: number;
}

interface RollbackResponse {
  sandboxID?: string;
  snapshotID?: string;
  status?: string;
}

/** `POST /sandboxes/{sandboxId}/rollback`. `snapshotId` is a snapshot ID or name. */
export async function rollback(
  config: ConnectionConfig,
  sandboxId: string,
  snapshotId: string,
  opts?: RollbackOpts,
): Promise<RollbackResult> {
  if (typeof snapshotId !== "string" || !snapshotId.trim()) {
    throw new InvalidArgumentError("snapshotId is required: the ID or name of a snapshot of this sandbox");
  }
  const body = await postJson<RollbackResponse>(
    config,
    `/sandboxes/${encodeURIComponent(sandboxId)}/rollback`,
    { snapshotID: snapshotId.trim() },
    { signal: opts?.signal, requestTimeoutMs: opts?.requestTimeoutMs ?? ROLLBACK_TIMEOUT_MS },
  );
  return {
    sandboxId: body?.sandboxID ?? sandboxId,
    snapshotId: body?.snapshotID ?? "",
    status: body?.status ?? "",
  };
}
