<!-- taito-go config migrate: generated checklist, replaced by the next run -->
# Migration checklist

What is left of the migration to Taito Go: 11 of 11 items are open.
`taito-go config migrate --check` writes this file again. An item about a file leaves the list when the
file is fixed. An item under "Decide" leaves it when you mark it as done here: replace `[ ]` with `[x]`.
Guide: https://taitounited.github.io/taito-go/legacy/migrate/

## Edit

- [ ] 1. Replace the command 'taito deployment-verify' of the Bash version <!-- call:.github/workflows/pipeline.yaml:deployment-verify -->
  - `.github/workflows/pipeline.yaml:30` `run: taito deployment-verify:${DEPLOY_ENV}`
  - Why: the Go version has no command or task named deployment-verify
  - Do: Rewrite the line with commands of the Go version (taito-go --help lists them), or remove the call.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-runs-a-command-of-the-bash-version
- [ ] 2. Move the package.json scripts of the Bash version into tasks <!-- task-scripts-rewrite -->
  - `package.json:4` `"taito-host-db-deploy": if [ ${taito_env} = 'local' ]; then npm run db-deploy:local; else bash scripts/migrate-job.sh...`
  - `package.json:7` `"taito-host-pr-cleanup": taito down:pr-${PR_NUMBER} && taito db drop:pr-${PR_NUMBER}`
  - Why: their tasks still run them with npm run: each has a condition, a pipe, a setting, a command of the Bash version or scripts run in parallel, which the migration does not turn into the command of a task
  - Do: For each script, write what it runs under its task in taito.yaml, with command and workingDirectory, or as commands with task and parallel steps; check it with 'taito-go NAME --plan'; then delete the script. A script that the project keeps for itself is renamed without the taito- prefix, and the task runs it under the new name.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#tasks-from-packagejson

## Decide

- [ ] 3. Decide whether to keep taito.yaml as one file or split it into parts <!-- config-parts -->
  - Why: the migration writes one taito.yaml, which has 244 lines here; a section or an environment can also be in a file of its own in .taito, such as .taito/databases.yaml, and which way reads better is up to the people of the project
  - Do: Ask the owner of the project; do not choose for them. To split, wait until 'taito-go config migrate --check' passes, move each chosen section with its key to .taito/SECTION.yaml, and run 'taito-go config validate'. Mark this as done either way.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#one-file-or-parts
- [ ] 4. Decide who creates the users of the database database in a new environment <!-- database-users:database -->
  - Why: the migration writes the users as users that exist, with passwordSecret of the database and connectPasswordSecret of a role, so that no command changes them. In an environment that does not exist yet, 'taito-go environment apply' then creates the database as a user that is not there, and fails; the Bash version created the users as the master user, whose password it asked for
  - Do: To let Taito create them, as 'taito-go database users' does: give roles.manager and roles.app a passwordSecret in place of passwordSecret of the database and connectPasswordSecret, and keep the password of masterUser in a secret that masterPasswordSecret names. If something else creates the users, such as Terraform, mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#databases
- [ ] 5. Add the section of the platform that runs the containers of the remote environments <!-- remote-containers -->
  - Why: status, logs, shell, exec and restart of a remote environment, as in taito-go logs:server:dev, read a kubernetes or cloudRun section, or compose with a host, and the migration found the settings of none: dev has no kubectl, helm or gcp-run plugin and no Compose server
  - Do: If you use those commands, add the section: for Cloud Run, cloudRun with the project, the region and a service for each target. If you do not, mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#containers-of-remote-environments
- [ ] 6. Run the test tasks once against a remote environment <!-- test-tasks -->
  - Why: the tasks test-server stand for 'util test' of the Bash version, which also tagged the image PROJECT-TARGET-tester:latest for the Compose service, passed the test_all_* and test_TARGET_* settings to the container, and exported the secrets of CI/CD to tmp/secrets/ENV. The tasks mount the secrets from ${TAITO_SECRET_FILES} instead, and leave the image and the settings to the Compose file
  - Do: Run 'taito-go test:TARGET:ENV --plan', then without --plan where the images exist. Docker must see the directory of TAITO_SECRET_FILES: run taito-go on the CI runner itself, not in a container that uses the Docker engine of the runner.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#test-suites
- [ ] 7. Run the CI/CD workflow once and check it <!-- ci-workflow -->
  - `.github/workflows/pipeline.yaml:8` `taito_image: ghcr.io/taitounited/taito-cli:ci-gcp`
  - `.github/workflows/pipeline.yaml:16` `image: ghcr.io/taitounited/taito-cli:ci-gcp`
  - Why: the migration replaces the image of the Bash version with the taito-tools image and renames the commands, but only a run shows that the workflow works. The taito-tools image has taito-go and the tools of its commands, and not Node.js, which the images of the Bash version had: a task that runs a package.json script needs npm where taito-go runs, and a task with secretFiles cannot mount them when taito-go runs in a container and uses the Docker engine of the runner. An action of the project that starts the image with docker run is not edited
  - Do: Run each command of the workflow with --plan on your computer, then push a branch and watch the run. If a step needs npm or mounts secret files, run taito-go on the runner with the GitHub Action (uses: TaitoUnited/taito-go@v1.0.0) instead of in the image, with 'tools: container' and the image as 'tools-image': the tools of the commands then still run in the image, so that you install no Terraform or Cloud SQL proxy on the runner yourself. Mark this as done when the run has passed.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] 8. Check the environment that CI/CD passes from a variable <!-- ci-branch-environment -->
  - `.github/workflows/pipeline.yaml:22` `taito "env-apply:${DEPLOY_ENV}"`
  - `.github/workflows/pipeline.yaml:23` `taito "db-recreate:${DEPLOY_ENV}"`
  - `.github/workflows/pipeline.yaml:25` `taito "db-deploy:${DEPLOY_ENV}"`
  - `.github/workflows/pipeline.yaml:26` `taito "deployment-deploy:${DEPLOY_ENV}" "${IMAGE_TAG}"`
  - `.github/workflows/pipeline.yaml:28` `run: taito "test:server:${DEPLOY_ENV}"`
  - `.github/workflows/pipeline.yaml:30` `run: taito deployment-verify:${DEPLOY_ENV}`
  - Why: the Bash version took the name of a Git branch for an environment, and read master and main as prod. The Go version takes only the environments of taito.yaml: with master it fails with 'environment master is not defined', so a production deployment from the master branch would stop
  - Do: Where the variable holds a branch name, map it to the environment before the command, such as with 'case "${BRANCH}" in master|main) DEPLOY_ENV=prod ;; *) DEPLOY_ENV=${BRANCH} ;; esac', and check the result with 'taito-go config explain --env "${DEPLOY_ENV}"'.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] 9. Give the deployments of CI/CD the image tag with -untested themselves <!-- ci-untested-tag -->
  - `.github/workflows/pipeline.yaml:26` `taito "deployment-deploy:${DEPLOY_ENV}" "${IMAGE_TAG}"`
  - Why: ci_exec_build is true in dev and pr-*. There a deployment of the Bash version in CI added -untested to the image tag, unless the tag had it or the file taitoflag_images_exist existed, because the build pushes TAG-untested and the pipeline promotes it to TAG after the tests. The Go version deploys the tag it is given, so the same command would deploy TAG, an image that does not exist yet. 'taito-go config migrate --check' cannot see this: the tag is a value of the run
  - Do: Where the pipeline deploys before it promotes the image, pass the tag with the suffix, such as 'taito-go deploy --env "${DEPLOY_ENV}" --image-tag "${IMAGE_TAG}-untested"', and pass the plain tag where it deploys an image that is promoted already. Check each with --plan. If the pipeline never built with the suffix, mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#the-untested-image-tag
- [ ] 10. Set the input variable taito_branch of the Terraform module gcp <!-- terraform-input:gcp:taito_branch -->
  - `scripts/terraform/gcp/main.tf:10` `variable "taito_branch" { type = string }`
  - Why: the Bash version passed it to the module while a command ran, and the Go version does not: it was the Git branch of the environment, which the Bash version worked out from the name of the environment
  - Do: Add it under deployments.terraform.gcp.variables in taito.yaml, with another value under each environment that needs one. The item goes when every environment with the module sets it; mark it as done if you give the variable a default in the module instead.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#terraform-modules

## Delete after verifying

- [ ] 11. Delete the configuration of the Bash version <!-- delete:bash-configuration -->
  - Why: nothing reads it after the migration, but 'taito-go config migrate --check' compares the project with it, so it stays until the check passes
  - Do: git rm -r scripts/taito scripts/terraform/gcp-deploy/templates/backend.tfvars scripts/terraform/gcp/templates/backend.tfvars taito-config.sh
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#delete-the-configuration-of-the-bash-version
