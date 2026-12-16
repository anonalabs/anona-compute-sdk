import { AuthenticationError } from "e2b";

/** Where an Anona Compute API key is created (the dashboard's API keys page). */
export const KEYS_URL = "https://compute.anonalabs.com";

export const MISSING_KEY_MESSAGE =
  `API key is required: create one in the Anona Compute dashboard at ${KEYS_URL} (API keys). ` +
  "Set the environment variable `ANONA_API_KEY` (or `E2B_API_KEY`), call " +
  'configure({ apiKey: "ac_..." }), or pass apiKey: "ac_..." to the method.';

function isE2BCloud(domain: string | undefined): boolean {
  const d = (domain ?? "").toLowerCase().replace(/\.$/, "");
  return ["e2b.app", "e2b.dev"].some((e) => d === e || d.endsWith(`.${e}`));
}

/**
 * Run `fn`; if the E2B SDK refuses for a missing API key with its message that
 * sends the user to e2b.dev, throw one that names the Anona dashboard instead.
 * Every other error, and a client pointed at E2B's own cloud, is left as it is.
 */
export async function withAnonaAuthError<T>(domain: string | undefined, fn: () => Promise<T>): Promise<T> {
  try {
    return await fn();
  } catch (error) {
    if (error instanceof AuthenticationError && error.message.includes("e2b.dev/dashboard") && !isE2BCloud(domain)) {
      throw new AuthenticationError(MISSING_KEY_MESSAGE);
    }
    throw error;
  }
}
