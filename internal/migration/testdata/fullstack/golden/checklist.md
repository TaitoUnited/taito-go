<!-- taito-go config migrate: generated checklist, replaced by the next run -->
# Migration checklist

What is left of the migration to the Go version of Taito CLI: 17 of 17 items are open.
`taito-go config migrate --check` writes this file again. An item about a file leaves the list when the
file is fixed. An item under "Decide" leaves it when you mark it as done here: replace `[ ]` with `[x]`.
Guide: https://taitounited.github.io/taito-go/legacy/migrate/

## Edit

- [ ] 1. Update cloudbuild.yaml for the Go version <!-- ci-file:cloudbuild.yaml -->
  - `cloudbuild.yaml:3` `name: taitounited/taito-cli:ci-gcp`
  - `cloudbuild.yaml:4` `args: ["taito", "ci-run:$BRANCH_NAME", "$COMMIT_SHA"]`
  - Why: the migration edits the workflows of GitHub Actions only
  - Do: Replace the image with ghcr.io/taitounited/taito-tools:VARIANT-1.0.0 and the command taito with taito-go, and check each command against the mapping table of the guide. The item goes when no line names the taito command or an image of the Bash version.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] 2. Replace taito_host_user_uid, which the Go version does not set <!-- state:taito_host_user_uid -->
  - `docker-compose.yaml:7` `USER_UID: ${taito_host_user_uid}`
  - Why: it was the user id of the developer, which the launcher of the Bash version exported; read a variable of your own with a default, such as ${HOST_UID:-1000}, and export HOST_UID in the shell where the id matters (Linux)
  - Do: Change each line so that it does not read taito_host_user_uid. The item goes when no file reads it, or when a file of the project sets it itself, as in taito_host_user_uid=VALUE.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting
- [ ] 3. Replace the command 'taito init' of the Bash version <!-- call:package.json:init -->
  - `package.json:6` `"taito-host-init": "taito -z ${taito_options} init:${taito_env} && npm run import-db-data",`
  - Why: the init of the Bash version prepared the databases of the environment: with the docker-compose plugin it created them, with the sqitch-db plugin it deployed the migrations, and --clean recreated them first. Run those commands instead, such as 'taito-go db recreate' and 'taito-go db deploy'
  - Do: Rewrite the line with commands of the Go version (taito-go --help lists them), or remove the call.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-runs-a-command-of-the-bash-version
- [ ] 4. Replace taito_options, which the Go version does not set <!-- state:taito_options -->
  - `package.json:6` `"taito-host-init": "taito -z ${taito_options} init:${taito_env} && npm run import-db-data",`
  - Why: it was the options of the running command; leave it out, as a command that a task runs does not repeat the options of its caller
  - Do: Change each line so that it does not read taito_options. The item goes when no file reads it, or when a file of the project sets it itself, as in taito_options=VALUE.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting
- [ ] 5. Replace the command 'taito clean' of the Bash version <!-- call:package.json:clean -->
  - `package.json:14` `"clean:all": "taito clean && echo cleaned"`
  - Why: the clean of the Bash version removed the containers, the images and the node_modules directories; run 'taito-go down' and remove the rest in the script
  - Do: Rewrite the line with commands of the Go version (taito-go --help lists them), or remove the call.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-runs-a-command-of-the-bash-version
- [ ] 6. Replace taito_mode, which the Go version does not set <!-- state:taito_mode -->
  - `scripts/deploy-notify.sh:7` `if [ "${taito_mode}" = ci ]; then`
  - Why: it was ci in the CI/CD images of the Bash version; read CI, which CI systems set to true
  - Do: Change each line so that it does not read taito_mode. The item goes when no file reads it, or when a file of the project sets it itself, as in taito_mode=VALUE.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting
- [ ] 7. Read company instead of taito_company in server/config.js <!-- reads:server/config.js:taito_company -->
  - `server/config.js:2` `module.exports = { company: process.env.taito_company };`
  - Why: the migration renames references only in Compose files, values files, shell scripts and package.json, where ${taito_company} can mean nothing else
  - Do: Replace taito_company with company. Taito gives it to Compose files, tasks and the steps that they run as an environment variable; a file that runs outside Taito must get the value another way.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting

## Decide

- [ ] 8. Check the values of the Helm release with a plan <!-- helm-values -->
  - Why: the helm plugin of the Bash version also set build.version, build.commit and the values of its templates from the settings, which the migration cannot see in the chart
  - Do: Run 'taito-go deploy --env ENV --image-tag TAG --plan' and compare the values with a release of the Bash version ('helm get values RELEASE').
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#kubernetes-and-helm
- [ ] 9. Write docker-bake.hcl and the images section for client and server <!-- images -->
  - Why: the Bash version built each directory with its Dockerfile.build and pushed the image to taito_container_registry itself; the Go version builds the targets of a Bake file, which the project does not have
  - Do: Copy the Bake file of the guide, with a target for each container, and add images.NAME with bakeFile, bakeTarget and imageTagVariable. Skip this if the CI workflow builds the images without Taito.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#images
- [ ] 10. Get the credentials of the cluster once on each computer <!-- kubernetes-credentials -->
  - Why: kubernetes.context is the context that gcloud names (gke_acme-zone_europe-west1_common-kube for dev); the Bash version fetched the credentials in its container on every run
  - Do: Run 'gcloud container clusters get-credentials common-kube' with --project and --zone or --region, also in the CI workflow.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#kubernetes-and-helm
- [ ] 11. Add kubernetes.targets with the label selector of each target <!-- kubernetes-targets -->
  - Why: the Bash version found the pods of a target by their names; the Go version selects them by labels, which taito-config.sh does not have
  - Do: Run 'kubectl get pods --show-labels -n orders-dev' and write, for each of client and server, kubernetes.targets.NAME.selector, such as app=orders-dev-server.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#kubernetes-and-helm
- [ ] 12. Add the secrets of dev under secrets <!-- secrets:dev -->
  - Why: the migration cannot tell where the Bash version kept orders-dev-db-app.password (random), orders-dev-db-mgr.password (random) and orders-dev-session.secret (random): it writes the files of the docker-compose plugin in local, and the secrets of the gcp-secrets, aws-secrets and aws-secrets-ssm plugins of an environment without the kubectl plugin, which kept secrets in Kubernetes
  - Do: Write each secret under secrets with the store that holds its value now (google, aws, kubernetes or file) and a generate setting, or secretDefaults for them all. 'taito-go config migrate --check' lists them until they are there.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#the-secrets-section
- [ ] 13. Add the secrets of prod under secrets <!-- secrets:prod -->
  - Why: the migration cannot tell where the Bash version kept orders-prod-db-app.password (random), orders-prod-db-mgr.password (random) and orders-prod-session.secret (random): it writes the files of the docker-compose plugin in local, and the secrets of the gcp-secrets, aws-secrets and aws-secrets-ssm plugins of an environment without the kubectl plugin, which kept secrets in Kubernetes
  - Do: Write each secret under secrets with the store that holds its value now (google, aws, kubernetes or file) and a generate setting, or secretDefaults for them all. 'taito-go config migrate --check' lists them until they are there.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#the-secrets-section
- [ ] 14. Run the test tasks once against a remote environment <!-- test-tasks -->
  - Why: the tasks test-server stand for 'util test' of the Bash version, which also tagged the image PROJECT-TARGET-tester:latest for the Compose service, passed the test_all_* and test_TARGET_* settings to the container, and exported the secrets of CI/CD to tmp/secrets/ENV. The tasks mount the secrets from ${TAITO_SECRET_FILES} instead, and leave the image and the settings to the Compose file
  - Do: Run 'taito-go test:TARGET:ENV --plan', then without --plan where the images exist. Docker must see the directory of TAITO_SECRET_FILES: run taito-go on the CI runner itself, not in a container that uses the Docker engine of the runner.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#test-suites
- [ ] 15. Update the documentation that shows commands of the Bash version <!-- docs -->
  - `README.md:3` `Start the project with 'taito start' and open it with 'taito open app'. (2 lines)`
  - Why: documentation is prose, which the migration does not rewrite
  - Do: Replace taito with taito-go and check each command against the mapping table of the guide. Most short forms, such as start, logs:server:dev and db connect:dev, stay as they are.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#documentation
- [ ] 16. Check the environment that CI/CD passes from a variable <!-- ci-branch-environment -->
  - `cloudbuild.yaml:4` `args: ["taito", "ci-run:$BRANCH_NAME", "$COMMIT_SHA"]`
  - Why: the Bash version took the name of a Git branch for an environment, and read master and main as prod. The Go version takes only the environments of taito.yaml: with master it fails with 'environment master is not defined', so a production deployment from the master branch would stop
  - Do: Where the variable holds a branch name, map it to the environment before the command, such as with 'case "${BRANCH}" in master|main) DEPLOY_ENV=prod ;; *) DEPLOY_ENV=${BRANCH} ;; esac', and check the result with 'taito-go config explain --env "${DEPLOY_ENV}"'.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow

## Delete after verifying

- [ ] 17. Delete the configuration of the Bash version <!-- delete:bash-configuration -->
  - Why: nothing reads it after the migration, but 'taito-go config migrate --check' compares the project with it, so it stays until the check passes
  - Do: git rm -r scripts/taito taito-config.sh
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#delete-the-configuration-of-the-bash-version
