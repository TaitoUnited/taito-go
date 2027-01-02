// @ts-check
import process from 'node:process';

import { unified } from '@astrojs/markdown-remark';
import starlight from '@astrojs/starlight';
import { defineConfig } from 'astro/config';
import starlightLinksValidator from 'starlight-links-validator';
import starlightLlmsTxt from 'starlight-llms-txt';
import starlightSidebarTopics from 'starlight-sidebar-topics';

import {
  docsIndexing,
  indexingIntegration,
  noSitemap,
} from './src/plugins/indexing.mjs';
import remarkBaseLinks from './src/plugins/remark-base-links.mjs';

// The site can be hosted anywhere: set DOCS_SITE and DOCS_BASE at build time.
const site = process.env.DOCS_SITE ?? 'https://taitounited.github.io';
const base = process.env.DOCS_BASE ?? '/taito-go';

// Absolute URL of the docs root, for the links in llms.txt.
const docsUrl = `${site.replace(/\/$/, '')}${base.replace(/\/$/, '')}/`;

// DOCS_INDEXING=on lets search engines index the site and builds a sitemap.
// It is off by default: every page then carries a noindex robots meta tag and
// there is no sitemap. See src/plugins/indexing.mjs.
const indexing = docsIndexing(process.env.DOCS_INDEXING);

const description =
  'Taito Go is an extensible toolkit for DevOps and NoOps: one set of commands for local development, environments, databases, secrets and deployments across cloud providers.';

// The sidebar of the knowledge base topic.
const KB_SIDEBAR = [
  'kb',
  {
    label: 'Troubleshooting',
    items: [
      'guides/troubleshooting',
      'kb/environment-not-defined',
      'kb/needs-an-environment',
      'kb/configure-compose',
      'kb/compose-needs-a-host',
      'kb/compose-services-overlap',
      'kb/compose-files-in-a-worktree',
      'kb/ssh-cannot-reach-docker-server',
      'kb/defaults-make-local-remote',
      'kb/target-not-configured',
      'kb/missing-tool',
      'kb/option-passed-on',
      'kb/plan-or-json-not-supported',
      'kb/database-connection-fails',
      'kb/secret-cannot-be-read',
      'kb/port-already-allocated',
      'kb/compose-services-errors',
      'kb/database-users-not-created',
      'kb/databases-entry-rejected',
      'kb/deploy-workflow-fails',
      'kb/environment-apply-fails',
      'kb/environment-destroy-leftovers',
      'kb/environment-pattern-errors',
      'kb/github-action-step-fails',
      'kb/helm-command-fails',
      'kb/image-bake-fails',
      'kb/kubernetes-command-fails',
      'kb/plugin-step-does-not-run',
      'kb/secret-cannot-be-stored',
      'kb/secrets-entry-rejected',
      'kb/task-fails-before-it-starts',
      'kb/terraform-module-fails',
    ],
  },
  {
    label: 'How-to',
    items: [
      'kb/preview-a-command',
      'kb/check-project-tools',
      'kb/use-taito-without-installing-tools',
      'kb/turn-off-colors',
      'kb/compose-server-secrets',
      'kb/database-command-starts-proxy',
      'kb/database-command-user',
      'kb/interrupt-a-command',
      'kb/secret-from-file-htpasswd-or-csr',
      'kb/tool-container-network',
      'kb/user-defaults-from-bash-config',
      'kb/write-a-secret-store-provider',
    ],
  },
  {
    label: 'Recipes',
    items: [
      { slug: 'recipes', label: 'All recipes' },
      'recipes/production-only-database',
      'recipes/canary-release',
      'recipes/secret-store-per-environment',
      'recipes/remote-database-proxy',
      'recipes/task-wrapping-a-command',
      'recipes/one-off-command-in-a-container',
      'recipes/compose-target-names',
      'recipes/links-per-environment',
      'recipes/organization-defaults',
    ],
  },
  {
    label: 'Migration',
    items: ['legacy/migrate'],
  },
];

export default defineConfig({
  // The page that the AI topic replaced; prompts and llms.txt used its URL.
  redirects: {
    '/guides/ai-agents': `${base.replace(/\/$/, '')}/ai/overview/`,
  },
  site,
  base,
  trailingSlash: 'always',

  // unified (remark) instead of the default processor, for remarkBaseLinks.
  markdown: {
    processor: unified({ remarkPlugins: [[remarkBaseLinks, { base }]] }),
  },

  integrations: [
    // Before Starlight, which adds @astrojs/sitemap unless it is already there.
    ...(indexing ? [] : [noSitemap()]),
    starlight({
      title: 'Taito Go',
      description,
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/TaitoUnited/taito-go',
        },
      ],
      editLink: {
        baseUrl: 'https://github.com/TaitoUnited/taito-go/edit/main/docs/',
      },
      lastUpdated: true,
      pagination: true,
      // custom.css sets the brand colours and applies the fonts, Geist for
      // body text and Geist Pixel for the page title, which
      // src/components/Fonts.astro loads and preloads.
      customCss: ['./src/keycap/keycap.css', './src/styles/custom.css'],
      // Markdown version of each page: a head link and the "Copy page" and
      // "View as Markdown" controls under the title (src/pages/[...slug].md.ts).
      // The keycap logos (src/keycap/): the "taito" word as the site title, a
      // single key in the hero, and the key sound picker before the theme
      // picker.
      components: {
        Head: './src/components/Head.astro',
        Header: './src/components/Header.astro',
        Hero: './src/components/Hero.astro',
        PageTitle: './src/components/PageTitle.astro',
        SiteTitle: './src/components/SiteTitle.astro',
        ThemeSelect: './src/components/ThemeSelect.astro',
      },
      plugins: [
        // Content links are root-relative (`/guides/…/`) and checked; only the
        // landing page uses page-relative links, because its hero and cards
        // cannot go through remarkBaseLinks.
        starlightLinksValidator({ errorOnRelativeLinks: false }),
        starlightLlmsTxt({
          projectName: 'Taito Go',
          description,
          details: [
            'These docs describe Taito Go. The command is `taito-go`, and a project is configured in `taito.yaml` at its root. The Bash version (`taito`, configured with `taito-config.sh`) is documented separately; the Go version does not run its commands.',
            'Notes for agents:',
            [
              '- Global options (`--env`, `--plan`, `--output`, `--verbose`) go after the command words, as in `taito-go links --env dev`; they also work before them (`taito-go --env dev links`), but any other option before the command words is a usage error (exit status 2). `--worktree NAME` goes before the command words only. For commands that pass arguments on (`task run`, `compose exec`, `compose run`, `kubernetes exec`, `database migrate`), they go before the target; `--plan`, or `--env` with a declared environment, after the target is refused (exit status 2), and a `--` before the target passes everything after it on unchanged.',
              '- Environments must be declared under `environments` in `taito.yaml`. Discover a project with `taito-go --help`, `taito-go COMMAND --help`, `taito-go config explain --env NAME`, `taito-go config validate` and `taito-go doctor`; preview with `--plan` before running commands that change an environment.',
              `- JSON Schema of taito.yaml: ${docsUrl}schema/taito.schema.json. JSON Schema of plugin manifests (taito-plugin.yaml): ${docsUrl}schema/taito-plugin.schema.json.`,
              `- Every command is in the CLI reference (${docsUrl}reference/cli/) and every taito.yaml setting in the configuration reference (${docsUrl}reference/config/). Start with the guides for tasks and the concepts for the model.`,
              `- Every page has a Markdown version: add \`.md\` to its path without the trailing slash, such as ${docsUrl}ai/overview.md. See ${docsUrl}ai/overview/ for how to use Taito in an agent.`,
            ].join('\n'),
          ].join('\n\n'),
          optionalLinks: [
            {
              label: 'taito.yaml JSON Schema',
              url: `${docsUrl}schema/taito.schema.json`,
              description:
                'validates and documents every setting of taito.yaml',
            },
            {
              label: 'taito-plugin.yaml JSON Schema',
              url: `${docsUrl}schema/taito-plugin.schema.json`,
              description: 'validates and documents plugin manifests',
            },
          ],
          customSets: [
            {
              label: 'Guides',
              paths: [
                'index',
                'start/**',
                'concepts/**',
                'guides/**',
                'providers/**',
                'kb/**',
                'recipes/**',
              ],
              description:
                'getting started, concepts, task-oriented guides, cloud provider pages, the knowledge base and recipes',
            },
            {
              label: 'AI agents',
              paths: ['ai/**', 'guides/local-development/worktrees'],
              description:
                'using Taito with coding agents: a prompt and an AGENTS.md snippet, how an agent discovers a project, safety rules, command-line pitfalls, and a local stack for each git worktree',
            },
            {
              label: 'Reference',
              paths: ['reference/**'],
              description:
                'every CLI command and global option, every taito.yaml section and setting, the plugin manifest, the plugin catalogue, exit codes and the glossary',
            },
            {
              label: 'Extending',
              paths: ['extend/**', 'legacy/**'],
              description:
                'project tasks, plugins, the extension SDK, and migrating from Taito CLI (Bash)',
            },
            {
              label: 'Tutorial',
              paths: ['tutorial/**'],
              description:
                'a hands-on course that takes one example project from local development to production',
            },
          ],
          promote: ['index', 'start/**', 'concepts/**'],
          demote: ['tutorial/**', 'legacy/**'],
          exclude: ['contributing/**'],
        }),
        // The site has six topics, each with its own sidebar. Header.astro
        // shows them as tabs.
        starlightSidebarTopics(
          [
            {
              label: 'Docs',
              link: '/start/what-is-taito/',
              icon: 'open-book',
              items: [
                {
                  label: 'Get started',
                  items: [
                    'start/what-is-taito',
                    'start/why-taito',
                    'start/installation',
                    'start/quick-start',
                    'start/first-remote-environment',
                    'start/core-commands',
                    'start/command-line-basics',
                    'start/comparisons',
                  ],
                },
                {
                  label: 'Concepts',
                  items: [
                    'concepts/projects-and-taito-yaml',
                    'concepts/environments',
                    'concepts/targets',
                    'concepts/zones',
                    'concepts/providers-and-plugins',
                    'concepts/secrets',
                    'concepts/variables',
                    'concepts/containers-and-tools',
                  ],
                },
                {
                  label: 'Set up a project',
                  items: [
                    'guides/configure/write-taito-yaml',
                    'guides/configure/environment-overrides',
                    'guides/configure/split-taito-yaml',
                    'guides/configure/user-and-organization-defaults',
                    'guides/configure/validate-and-explain',
                    'guides/links-and-tools/links',
                  ],
                },
                {
                  label: 'Develop locally',
                  items: [
                    'guides/local-development/start-and-stop',
                    'guides/local-development/compose-services',
                    'guides/local-development/logs-shell-exec',
                    'guides/local-development/copy-files',
                    'guides/local-development/recreate-and-clean-up',
                    'guides/local-development/worktrees',
                  ],
                },
                {
                  label: 'Environments',
                  items: [
                    'guides/environments/sign-in',
                    'guides/environments/create',
                    'guides/environments/inspect',
                    'guides/environments/destroy',
                  ],
                },
                {
                  label: 'Databases',
                  items: [
                    'guides/databases/connect',
                    'guides/databases/dump-import-restore',
                    'guides/databases/create-drop-recreate',
                    'guides/databases/migrations',
                    'guides/databases/users-and-roles',
                    'guides/databases/tls-and-proxies',
                  ],
                },
                {
                  label: 'Secrets',
                  items: [
                    'guides/secrets/add-a-secret',
                    'guides/secrets/read-and-write',
                    'guides/secrets/generated-secrets',
                    'guides/secrets/secret-stores',
                  ],
                },
                {
                  label: 'Build and release',
                  items: [
                    'guides/build-and-release/build-images',
                    'guides/build-and-release/promote-images',
                    'guides/build-and-release/promote-branches',
                    'guides/build-and-release/load-images',
                    'guides/build-and-release/versioning',
                  ],
                },
                {
                  label: 'Deploy',
                  items: [
                    'guides/deploy/workflows',
                    'guides/deploy/helm',
                    'guides/deploy/terraform',
                    'guides/deploy/pulumi',
                    'guides/deploy/cloud-run',
                    'guides/deploy/kubernetes',
                    'guides/deploy/compose-server',
                  ],
                },
                {
                  label: 'CI/CD',
                  items: [
                    'guides/ci-cd/overview',
                    'guides/ci-cd/github-actions',
                    'guides/ci-cd/pull-request-environments',
                    'guides/ci-cd/gitlab-bitbucket-azure',
                    'guides/ci-cd/google-cloud-build',
                    'guides/ci-cd/jenkins',
                    'guides/ci-cd/secrets-and-registries',
                  ],
                },
                {
                  label: 'Operate zones',
                  items: [
                    'guides/zones/create',
                    'guides/zones/maintain',
                    'guides/zones/monitoring',
                    'guides/zones/backup-and-recovery',
                  ],
                },
                {
                  label: 'Providers',
                  items: [
                    'providers/google-cloud',
                    'providers/google-cloud-run',
                    'providers/kubernetes',
                    'providers/docker-compose',
                    'providers/aws',
                    'providers/azure',
                    'providers/upcloud',
                    'providers/linux-ssh',
                  ],
                },
              ],
            },
            {
              label: 'AI',
              link: '/ai/overview/',
              icon: 'comment-alt',
              items: [
                {
                  label: 'AI agents',
                  items: [
                    'ai/overview',
                    'ai/agent-policy',
                    'ai/command-effects',
                    'ai/prompt-and-agents-md',
                    'ai/discover-a-project',
                    'ai/command-line-pitfalls',
                  ],
                },
              ],
            },
            {
              label: 'Reference',
              link: '/reference/cli/',
              icon: 'list-format',
              items: [
                {
                  label: 'CLI commands',
                  items: [{ autogenerate: { directory: 'reference/cli' } }],
                },
                {
                  label: 'taito.yaml',
                  items: [{ autogenerate: { directory: 'reference/config' } }],
                },
                {
                  label: 'More',
                  items: [
                    'reference/automation',
                    'reference/exit-codes',
                    'reference/glossary',
                  ],
                },
              ],
            },
            {
              label: 'Extend',
              link: '/extend/tasks/',
              icon: 'puzzle',
              items: [
                {
                  label: 'Extend Taito',
                  items: [
                    'extend/tasks',
                    'extend/plugins',
                    'extend/plugin-settings',
                    'extend/remote-plugins',
                    'extend/sdk',
                    'extend/testing-plugins',
                    'extend/templates',
                  ],
                },
                {
                  label: 'Contribute',
                  items: [
                    'contributing/architecture',
                    'contributing/development-setup',
                    'contributing/testing',
                    'contributing/writing-documentation',
                    'contributing/release-process',
                  ],
                },
              ],
            },
            {
              label: 'Tutorial',
              link: '/tutorial/01-start-a-new-project/',
              icon: 'rocket',
              items: [
                {
                  label: 'From laptop to production',
                  items: [
                    'tutorial/01-start-a-new-project',
                    'tutorial/02-local-development',
                    'tutorial/03-version-control',
                    'tutorial/04-remote-environments',
                    'tutorial/05-configuration-and-secrets',
                    'tutorial/06-databases-and-files',
                    'tutorial/07-cloud-services-and-terraform',
                    'tutorial/08-production-setup',
                    'tutorial/09-running-in-production',
                    'tutorial/10-custom-tasks-and-plugins',
                    'tutorial/11-zones',
                  ],
                },
              ],
            },
            {
              label: 'Knowledge base',
              link: '/kb/',
              icon: 'information',
              items: KB_SIDEBAR,
            },
          ],
          // The landing page has no sidebar and belongs to no topic.
          { exclude: ['/', '/index'] }
        ),
      ],
    }),
    // After Starlight, so that it checks the pages and the sitemap last.
    indexingIntegration({ indexing, siteUrl: docsUrl }),
  ],
});
