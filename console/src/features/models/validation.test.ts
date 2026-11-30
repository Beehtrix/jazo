// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

import { describe, expect, it } from "vitest";

import { checkDeploy, defaultInstanceName, type DeployValues } from "./validation";

const base: DeployValues = { name: "qwen2-5-7b", target: "", gpuFraction: "", gpuCount: "", minReplicas: "1", maxReplicas: "1" };

describe("defaultInstanceName", () => {
  it("replaces the dots of the entry by dashes, as the API does", () => {
    expect(defaultInstanceName("qwen2.5-0.5b-instruct")).toBe("qwen2-5-0-5b-instruct");
  });
});

describe("checkDeploy", () => {
  it("accepts the defaults", () => {
    expect(checkDeploy(base, { gpu: true })).toEqual({});
  });

  it("wants the instance name to be a DNS label of 63 characters at most", () => {
    expect(checkDeploy({ ...base, name: "x".repeat(63) }, { gpu: true })).toEqual({});
    expect(checkDeploy({ ...base, name: "x".repeat(64) }, { gpu: true }).name).toMatch(/^Le nom de l'instance doit être une étiquette DNS de 63/);
    expect(checkDeploy({ ...base, name: "Qwen.2" }, { gpu: true }).name).toBeTruthy();
  });

  it("accepts an empty instance name: the API then takes the default one", () => {
    expect(checkDeploy({ ...base, name: "" }, { gpu: true })).toEqual({});
    expect(checkDeploy({ ...base, name: "  " }, { gpu: true })).toEqual({});
  });

  it.each(["0.5", "0.05", "0.99", "0.1"])("accepts the GPU fraction %s", (f) => {
    expect(checkDeploy({ ...base, gpuFraction: f }, { gpu: true })).toEqual({});
  });

  it.each(["1", "0", "0.0", "0.00", "0.125", ".5", "0,5", "1.0", "-0.5"])("refuses the GPU fraction %j", (f) => {
    expect(checkDeploy({ ...base, gpuFraction: f }, { gpu: true }).gpuFraction).toBe(
      "La fraction de GPU s'écrit 0.xx : strictement entre 0 et 1, deux décimales au plus (par exemple « 0.5 »).",
    );
  });

  it.each(["1", "8"])("accepts %s whole GPUs", (n) => {
    expect(checkDeploy({ ...base, gpuCount: n }, { gpu: true })).toEqual({});
  });

  it.each(["0", "9", "1.5", "un"])("refuses %j whole GPUs", (n) => {
    expect(checkDeploy({ ...base, gpuCount: n }, { gpu: true }).gpuCount).toBe("Le nombre de GPU est un entier de 1 à 8.");
  });

  it("refuses a GPU fraction and a GPU count together", () => {
    expect(checkDeploy({ ...base, gpuFraction: "0.5", gpuCount: "1" }, { gpu: true }).gpuCount).toBe(
      "La fraction et le nombre de GPU sont exclusifs : n'indiquez que l'un des deux.",
    );
  });

  it("ignores the GPU fields of a model that takes none (llama.cpp)", () => {
    expect(checkDeploy({ ...base, gpuFraction: "2", gpuCount: "x" }, { gpu: false })).toEqual({});
  });

  it("wants 1 to 64 replicas, the maximum at least the minimum", () => {
    expect(checkDeploy({ ...base, minReplicas: "0" }, { gpu: true }).minReplicas).toBe("Le nombre minimal de répliques est un entier de 1 à 64.");
    expect(checkDeploy({ ...base, maxReplicas: "65" }, { gpu: true }).maxReplicas).toBe("Le nombre maximal de répliques est un entier de 1 à 64.");
    expect(checkDeploy({ ...base, minReplicas: "3", maxReplicas: "2" }, { gpu: true }).maxReplicas).toBe(
      "Le nombre maximal de répliques doit être supérieur ou égal au minimal (3).",
    );
    expect(checkDeploy({ ...base, minReplicas: "2", maxReplicas: "5" }, { gpu: true })).toEqual({});
  });
});
