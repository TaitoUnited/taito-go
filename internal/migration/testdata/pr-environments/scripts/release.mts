import { execSync } from "node:child_process";

// Deploys a release; run it after the build.
const usage = "Usage: release.mts VERSION, or taito release:prod";
execSync("env taito_mode=ci taito deployment deploy:prod " + process.argv[2]);
console.log("taito is not needed here; see the README");
