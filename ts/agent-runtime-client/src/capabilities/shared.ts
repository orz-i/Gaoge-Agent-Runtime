import type { RuntimeOperation } from "../operations.gen.js";
import type { RequestOptions } from "../runtime-client.js";

export type CapabilityRequest = <T>(op: RuntimeOperation, init?: RequestInit, request?: RequestOptions) => Promise<T>;
