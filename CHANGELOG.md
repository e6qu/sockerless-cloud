# Changelog

## [3.15.0](https://github.com/e6qu/sockerless-cloud/compare/v3.14.0...v3.15.0) (2026-12-26)


### Features

* dual-stack VPCs and interface endpoint IPv6 and DNS options ([#433](https://github.com/e6qu/sockerless-cloud/issues/433)) ([52e279d](https://github.com/e6qu/sockerless-cloud/commit/52e279dd3bcf2b04dc53940390cf5c0e2d82b2c5))

## [3.14.0](https://github.com/e6qu/sockerless-cloud/compare/v3.13.0...v3.14.0) (2026-12-22)


### Features

* **aws:** serve interface endpoint nodes over HTTPS under a CA every workload trusts ([#430](https://github.com/e6qu/sockerless-cloud/issues/430)) ([870b41b](https://github.com/e6qu/sockerless-cloud/commit/870b41ba5ba23c7e5b372922ba75625189161358))

## [3.13.0](https://github.com/e6qu/sockerless-cloud/compare/v3.12.0...v3.13.0) (2026-12-21)


### Features

* **aws:** serve Amazon API Gateway HTTP APIs on sim/gateway ([#428](https://github.com/e6qu/sockerless-cloud/issues/428)) ([bb13659](https://github.com/e6qu/sockerless-cloud/commit/bb13659ce19fd6da32cde35083ef427586aba899))

## [3.12.0](https://github.com/e6qu/sockerless-cloud/compare/v3.11.0...v3.12.0) (2026-12-19)


### Features

* **aws:** serve Amazon API Gateway REST stages on the sim/gateway runner ([#424](https://github.com/e6qu/sockerless-cloud/issues/424)) ([70e3017](https://github.com/e6qu/sockerless-cloud/commit/70e3017e81962d4b34933e1533edeab1c3f892b8))
* **azure:** serve API Management's gatewayUrl on sim/gateway ([#427](https://github.com/e6qu/sockerless-cloud/issues/427)) ([1819712](https://github.com/e6qu/sockerless-cloud/commit/18197123267cfbafeb2109b096adf5d279477da3))
* **gcp:** serve Google Cloud API Gateway's gateways on sim/gateway ([#426](https://github.com/e6qu/sockerless-cloud/issues/426)) ([f7c7c54](https://github.com/e6qu/sockerless-cloud/commit/f7c7c54338171b5849b29ee5cd3439bf72d14d44))

## [3.11.0](https://github.com/e6qu/sockerless-cloud/compare/v3.10.0...v3.11.0) (2026-12-13)


### Features

* **aws:** EC2 boot modes, fleets through RunInstances, root volume replacement and fast snapshot restore ([#422](https://github.com/e6qu/sockerless-cloud/issues/422)) ([98a2d8f](https://github.com/e6qu/sockerless-cloud/commit/98a2d8fb69416bb4053a526a31f6c94bd5f66942))

## [3.10.0](https://github.com/e6qu/sockerless-cloud/compare/v3.9.3...v3.10.0) (2026-12-11)


### Features

* **sim:** shared asymmetric cryptography and soft-delete deadlines; fix the spec refresh ([#419](https://github.com/e6qu/sockerless-cloud/issues/419)) ([406eef9](https://github.com/e6qu/sockerless-cloud/commit/406eef93ae33d058df14bcf444a0d872ed92d53a))

## [3.9.3](https://github.com/e6qu/sockerless-cloud/compare/v3.9.2...v3.9.3) (2026-12-02)


### Bug Fixes

* append CloudWatch samples without rewriting history ([#416](https://github.com/e6qu/sockerless-cloud/issues/416)) ([fd731c3](https://github.com/e6qu/sockerless-cloud/commit/fd731c3be788a8f1d31ae0c557028f5c16506dfc))

## [3.9.2](https://github.com/e6qu/sockerless-cloud/compare/v3.9.1...v3.9.2) (2026-12-01)


### Bug Fixes

* restore GCP startup and AWS console sign-out ([#414](https://github.com/e6qu/sockerless-cloud/issues/414)) ([65328fe](https://github.com/e6qu/sockerless-cloud/commit/65328fe81f6407f7b912c06e1737ef660b10b939))

## [3.9.1](https://github.com/e6qu/sockerless-cloud/compare/v3.9.0...v3.9.1) (2026-11-29)


### Bug Fixes

* patch simulator runtimes and verify dependency quarantine ([#412](https://github.com/e6qu/sockerless-cloud/issues/412)) ([d67e5b9](https://github.com/e6qu/sockerless-cloud/commit/d67e5b932eaaedb454c76a923179c028e5d18524))

## [3.9.0](https://github.com/e6qu/sockerless-cloud/compare/v3.8.0...v3.9.0) (2026-11-10)


### Features

* **aws:** deliver CloudWatch Logs subscription filters ([#409](https://github.com/e6qu/sockerless-cloud/issues/409)) ([268abdb](https://github.com/e6qu/sockerless-cloud/commit/268abdb414c1f403f670b0ec65dad6e45415e2cc))

## [3.8.0](https://github.com/e6qu/sockerless-cloud/compare/v3.7.0...v3.8.0) (2026-11-09)


### Features

* Compute Gallery, Logs transformers, CI caches (batch 3) ([#407](https://github.com/e6qu/sockerless-cloud/issues/407)) ([cf59c45](https://github.com/e6qu/sockerless-cloud/commit/cf59c454eb2d2003935b1b8c556d36304cd6f2f2))

## [3.7.0](https://github.com/e6qu/sockerless-cloud/compare/v3.6.0...v3.7.0) (2026-11-09)


### Features

* fidelity batch 2 across AWS, Google Cloud and Azure ([ec9f131](https://github.com/e6qu/sockerless-cloud/commit/ec9f131730b3845cc8872270b50a2e5407ad3628))

## [3.6.0](https://github.com/e6qu/sockerless-cloud/compare/v3.5.1...v3.6.0) (2026-11-08)


### Features

* fidelity batch across AWS, Google Cloud and Azure, and cached CI tools ([33f81e5](https://github.com/e6qu/sockerless-cloud/commit/33f81e592836190ebcbf2d776cbfe8d6d0c77958))

## [3.5.1](https://github.com/e6qu/sockerless-cloud/compare/v3.5.0...v3.5.1) (2026-11-08)


### Bug Fixes

* bundle Azure, AWS and Google Cloud fidelity fixes and spec vendoring ([bd2638c](https://github.com/e6qu/sockerless-cloud/commit/bd2638c9b7070d33661ba70f1ae8fcdb36b24177))

## [3.5.0](https://github.com/e6qu/sockerless-cloud/compare/v3.4.0...v3.5.0) (2026-11-07)


### Features

* route workloads by their route tables and run Gateway Load Balancers ([c6a1de9](https://github.com/e6qu/sockerless-cloud/commit/c6a1de951b56ac7f07b6ad2ab9ea01282bc9c49c))

## [3.4.0](https://github.com/e6qu/sockerless-cloud/compare/v3.3.12...v3.4.0) (2026-11-07)


### Features

* **aws:** serve Amazon Cognito user pools and run ALB authenticate actions ([c912ebf](https://github.com/e6qu/sockerless-cloud/commit/c912ebfa3306602b99620aaf6c13086a565ce5e5))

## [3.3.12](https://github.com/e6qu/sockerless-cloud/compare/v3.3.11...v3.3.12) (2026-11-06)


### Bug Fixes

* **cache:** roll cache upgrades, announce cluster ports and keep pending state ([d8f64bc](https://github.com/e6qu/sockerless-cloud/commit/d8f64bcb728f301821749749e89942e529b04b3b))

## [3.3.11](https://github.com/e6qu/sockerless-cloud/compare/v3.3.10...v3.3.11) (2026-11-06)


### Bug Fixes

* **aws:** route Network Load Balancer flows by hash and source_ip stickiness ([3fa06d0](https://github.com/e6qu/sockerless-cloud/commit/3fa06d05d991715a00bb7f91eec8d3c173e21310))

## [3.3.10](https://github.com/e6qu/sockerless-cloud/compare/v3.3.9...v3.3.10) (2026-11-06)


### Bug Fixes

* **aws:** model API Gateway domains and stages, keep EFS encryption ([eadcbf0](https://github.com/e6qu/sockerless-cloud/commit/eadcbf060711f3e0638b4e11574e4b6706e0131e))

## [3.3.9](https://github.com/e6qu/sockerless-cloud/compare/v3.3.8...v3.3.9) (2026-11-05)


### Bug Fixes

* **aws:** honour Auto Scaling tag propagation and filters, Route 53 NoSuchChange ([cd72180](https://github.com/e6qu/sockerless-cloud/commit/cd721807a378f0a17d5fb3d90c0dd4579918dafb))

## [3.3.8](https://github.com/e6qu/sockerless-cloud/compare/v3.3.7...v3.3.8) (2026-11-05)


### Bug Fixes

* **aws:** run the Organizations all-features migration and page its lists ([413107b](https://github.com/e6qu/sockerless-cloud/commit/413107b1aa5820c241ba76861f1c7556c2f4ced0))
* **gcp:** source Cloud SQL backup and Firestore pipeline permissions ([ba3fca1](https://github.com/e6qu/sockerless-cloud/commit/ba3fca1135b54392d7a6d2c662c4c2507f0634ac))

## [3.3.7](https://github.com/e6qu/sockerless-cloud/compare/v3.3.6...v3.3.7) (2026-11-05)


### Bug Fixes

* **aws:** encode EC2 refusals and hold Organizations handshakes to their parties ([ed16168](https://github.com/e6qu/sockerless-cloud/commit/ed16168b4db1d7c15fe606d6afa00b8a613aea1b))
* **aws:** gate AWS Organizations callers and keep removed accounts standalone ([526a78d](https://github.com/e6qu/sockerless-cloud/commit/526a78dc38a95034ca84436b49bf5ec15438c1e9))

## [3.3.6](https://github.com/e6qu/sockerless-cloud/compare/v3.3.5...v3.3.6) (2026-11-04)


### Bug Fixes

* **aws:** host IAM per account, with root users, SCPs and source identity ([#380](https://github.com/e6qu/sockerless-cloud/issues/380)) ([1159ef2](https://github.com/e6qu/sockerless-cloud/commit/1159ef2dc86179a4d6be52d40c45b5a4f83dee3f))

## [3.3.5](https://github.com/e6qu/sockerless-cloud/compare/v3.3.4...v3.3.5) (2026-11-03)


### Bug Fixes

* **aws:** hold AWS STS root, session-token and MFA sessions to AWS's rules ([#378](https://github.com/e6qu/sockerless-cloud/issues/378)) ([7ef4e52](https://github.com/e6qu/sockerless-cloud/commit/7ef4e5206d2920fd55e328ae157fb0415a6d15c6))

## [3.3.4](https://github.com/e6qu/sockerless-cloud/compare/v3.3.3...v3.3.4) (2026-11-02)


### Bug Fixes

* **aws:** hold AWS STS sessions to their boundary, session policies, duration and MFA ([#377](https://github.com/e6qu/sockerless-cloud/issues/377)) ([120a757](https://github.com/e6qu/sockerless-cloud/commit/120a757f74512b2064926dae0b0b3913d4425ad7))
* move real data through ElastiCache and Azure Cache for Redis, and run ElastiCache engine controls in the engine ([#375](https://github.com/e6qu/sockerless-cloud/issues/375)) ([b7f8b9b](https://github.com/e6qu/sockerless-cloud/commit/b7f8b9bcdbc2cdaa4ed4761dafe72ab3ed346a78))

## [3.3.3](https://github.com/e6qu/sockerless-cloud/compare/v3.3.2...v3.3.3) (2026-11-01)


### Bug Fixes

* **gcp:** run Cloud SQL instance operations, certificates, export/import and executeSql for real ([#373](https://github.com/e6qu/sockerless-cloud/issues/373)) ([36aee89](https://github.com/e6qu/sockerless-cloud/commit/36aee89c15a39fd3c414830ca4b2d304983c3ade))

## [3.3.2](https://github.com/e6qu/sockerless-cloud/compare/v3.3.1...v3.3.2) (2026-11-01)


### Bug Fixes

* **gcp:** do the real work in Cloud KMS, Compute Engine, Secret Manager, Cloud Build, Cloud Logging and Firestore ([#371](https://github.com/e6qu/sockerless-cloud/issues/371)) ([d595560](https://github.com/e6qu/sockerless-cloud/commit/d595560b5a4f9657082786a5432974b2591e996d))

## [3.3.1](https://github.com/e6qu/sockerless-cloud/compare/v3.3.0...v3.3.1) (2026-11-01)


### Bug Fixes

* **gcp:** serve Spanner at its own host, serve Cloud Quotas, and type credential refusals ([#369](https://github.com/e6qu/sockerless-cloud/issues/369)) ([aca9445](https://github.com/e6qu/sockerless-cloud/commit/aca94453ee20a0a3bcccf6e75921d76e1515a28c))

## [3.3.0](https://github.com/e6qu/sockerless-cloud/compare/v3.2.0...v3.3.0) (2026-10-31)


### Features

* **aws:** bound EC2 launches by host memory, score Spot placement, and order ECS containers ([#367](https://github.com/e6qu/sockerless-cloud/issues/367)) ([2fe1b82](https://github.com/e6qu/sockerless-cloud/commit/2fe1b82dc6ecfb2a3a64995898724504d8a72a8f))

## [3.2.0](https://github.com/e6qu/sockerless-cloud/compare/v3.1.0...v3.2.0) (2026-10-30)


### Features

* **gcp:** enforce IAM policy on every REST and gRPC method ([#362](https://github.com/e6qu/sockerless-cloud/issues/362)) ([023d8ed](https://github.com/e6qu/sockerless-cloud/commit/023d8ed276b0130c1e2d64c668a13438a7f1435d))


### Bug Fixes

* **azure:** detect a Container Apps target port and drop consumer-aware behaviour ([#365](https://github.com/e6qu/sockerless-cloud/issues/365)) ([b382342](https://github.com/e6qu/sockerless-cloud/commit/b38234202d7cf5780e5f61b2f0fdd376407b9a60))
* close the instance metadata gaps across AWS, Google Cloud and Azure ([#366](https://github.com/e6qu/sockerless-cloud/issues/366)) ([1059c23](https://github.com/e6qu/sockerless-cloud/commit/1059c23b09d8ba86ad29ec6d1d874968abe2e8d7))
* **gcp:** take each method's permission from its REST reference page; feat(aws): EC2 supportability scores ([#364](https://github.com/e6qu/sockerless-cloud/issues/364)) ([3464638](https://github.com/e6qu/sockerless-cloud/commit/34646385028dd66bf0b344b7b0bf60b2e7c0eeaa))

## [3.1.0](https://github.com/e6qu/sockerless-cloud/compare/v3.0.1...v3.1.0) (2026-10-27)


### Features

* enforce Google Cloud IAM and Azure RBAC; refactor: cut docs and comments to what they must say ([#358](https://github.com/e6qu/sockerless-cloud/issues/358)) ([e02463b](https://github.com/e6qu/sockerless-cloud/commit/e02463b46a841bd96757bdb562c7d8fa543abccc))

## [3.0.1](https://github.com/e6qu/sockerless-cloud/compare/v3.0.0...v3.0.1) (2026-10-26)


### Bug Fixes

* build for macOS and the AWS image again; docs: the build-your-own-cloud guide and a tutorial tested end to end ([#354](https://github.com/e6qu/sockerless-cloud/issues/354)) ([3e7c39e](https://github.com/e6qu/sockerless-cloud/commit/3e7c39e07e87c500806b6cb566c1bfac86b75d7a))

## [3.0.0](https://github.com/e6qu/sockerless-cloud/compare/v2.4.0...v3.0.0) (2026-10-25)


### ⚠ BREAKING CHANGES

* remove host privilege; engine networks, sidecars, placement, node agent

### Features

* a restarted simulator adopts its node agent and guests ([972a672](https://github.com/e6qu/sockerless-cloud/commit/972a6727bf56d7673a5422bd9d31fc12f0831639))
* Amazon ECS Fargate and Container Apps run on guests in CI ([608fb43](https://github.com/e6qu/sockerless-cloud/commit/608fb439c4f19343fa8da5ebd6e109b525cca562))
* Amazon RDS Multi-AZ standby engines and ForceFailover ([#290](https://github.com/e6qu/sockerless-cloud/issues/290)) ([46c780c](https://github.com/e6qu/sockerless-cloud/commit/46c780cb90788f006340d746081ca24eb33c2357))
* answer Route 53 aliases to load balancers with their addresses ([3ff433f](https://github.com/e6qu/sockerless-cloud/commit/3ff433f0e64fee8f21245c03e10c83f6b6356655))
* answer Route 53, Azure DNS and Cloud DNS zones through a shared sim/dnsserver ([#315](https://github.com/e6qu/sockerless-cloud/issues/315)) ([ccffd6a](https://github.com/e6qu/sockerless-cloud/commit/ccffd6a10becd01d6bd73c146b877fa0c0e69989))
* **aws:** log Amazon SNS delivery status and publish topic metrics ([#307](https://github.com/e6qu/sockerless-cloud/issues/307)) ([9d15be5](https://github.com/e6qu/sockerless-cloud/commit/9d15be50f72fe0ee9c1f82c3f816669a0958ae94))
* BigQuery SQL engine, query destinations, key paging, docker log rotation ([7354b46](https://github.com/e6qu/sockerless-cloud/commit/7354b46c50d7dfd9d1f2abb6cbac50635a75644b))
* Cloud Map hosted zones, BigQuery log sinks and SNS topic fidelity ([#320](https://github.com/e6qu/sockerless-cloud/issues/320)) ([f9c3702](https://github.com/e6qu/sockerless-cloud/commit/f9c37021b30e7751f6faea82e8e47b8dcf773dc9))
* Cloud Map instance health in DNS answers; BigQuery BOOL predicates ([717f446](https://github.com/e6qu/sockerless-cloud/commit/717f446d3f8b9b661c1b4fed1887b41678c487ad))
* cloud-init runs #cloud-config user data on the instance images ([2ae669c](https://github.com/e6qu/sockerless-cloud/commit/2ae669ccbc93c6a784705de3abcdb2c2ef4757a6))
* container groups place through the backend and a guest takes members ([87245e3](https://github.com/e6qu/sockerless-cloud/commit/87245e38b241e77ec20818cb53ba5c4fff4f7fb8))
* each AWS workload holds its role through its own service's channel ([86a2709](https://github.com/e6qu/sockerless-cloud/commit/86a2709f842a79a414b26218299d2708d004aa10))
* ECS service utilization metrics; ALB minutes at close; warm base images ([512f0b9](https://github.com/e6qu/sockerless-cloud/commit/512f0b9e1ed8c57be1c8952469e4a89810523fb2))
* engine volumes and single files reach guests as shares ([a9934c5](https://github.com/e6qu/sockerless-cloud/commit/a9934c5806137685b2780020b4a45e96275606f3))
* evaluate Route 53 CloudWatch alarm health checks ([6f810a1](https://github.com/e6qu/sockerless-cloud/commit/6f810a1a60c18ffaf109de563dec8458ce44d777))
* extract the remaining service libraries, overhaul the docs and plan, and unblock releases ([#352](https://github.com/e6qu/sockerless-cloud/issues/352)) ([be9dc05](https://github.com/e6qu/sockerless-cloud/commit/be9dc05711fdc31a7d25d7cf8d25bb23422981ac))
* file shares and further networks reach guests, and App Service runs on guests in CI ([b28c216](https://github.com/e6qu/sockerless-cloud/commit/b28c216dba26ecfec776c2c1844a4a353862f29a))
* finish stage 8 with Azure Monitor Logs retention, Cloud Logging routing and key-cursor list pages ([#313](https://github.com/e6qu/sockerless-cloud/issues/313)) ([5a510a3](https://github.com/e6qu/sockerless-cloud/commit/5a510a33985009909bb63b3136556454ff25b155))
* forwarded-request headers on front ends and per-type ELB attributes ([#283](https://github.com/e6qu/sockerless-cloud/issues/283)) ([cd49050](https://github.com/e6qu/sockerless-cloud/commit/cd49050d0f6fdb00f11076505052349bd53cfb87))
* NAT gateway, Cloud NAT and Azure NAT Gateway data planes on guests ([6276695](https://github.com/e6qu/sockerless-cloud/commit/627669552ccb2a60c8bad8ee751e86d9b200f26f))
* one sim/machine lifecycle for the three clouds' virtual machines ([81c003f](https://github.com/e6qu/sockerless-cloud/commit/81c003fcab0229d905de2759624b6d51f7cc2f9b))
* probe Route 53 health checks and route record sets by policy ([7e6a3e1](https://github.com/e6qu/sockerless-cloud/commit/7e6a3e1e1d5d7f0c3a4d1ef995dfee80c66b038d))
* provision Container Apps revisions after the write answers ([381842a](https://github.com/e6qu/sockerless-cloud/commit/381842affd005e988a51114889f9ad9f5958ef11))
* record Amazon RDS events from the vendored event table ([f3ef052](https://github.com/e6qu/sockerless-cloud/commit/f3ef0525ae99ab43113ba405176cb76079486c00))
* register Azure VMs in private zones and apply Cloud DNS policies ([1f24a05](https://github.com/e6qu/sockerless-cloud/commit/1f24a050925b61366c10102d23626704ae2a769d))
* remove host privilege; engine networks, sidecars, placement, node agent ([d900a24](https://github.com/e6qu/sockerless-cloud/commit/d900a243d351aa35803435084cb9e9b9e4c5dcd8))
* replica sets for Cloud Run worker pools and Container Apps revisions ([c5a13f0](https://github.com/e6qu/sockerless-cloud/commit/c5a13f00bb9860d77dccfbdc774182ad8e1c259b))
* revisions and traffic for Cloud Run, Container Apps and Amazon ECS ([4767877](https://github.com/e6qu/sockerless-cloud/commit/476787756fce811feb7d3830f7fd2ad4c85c415d))
* run Container Apps probes and init containers ([#346](https://github.com/e6qu/sockerless-cloud/issues/346)) ([49c9e00](https://github.com/e6qu/sockerless-cloud/commit/49c9e003c68295b91b9c89281549679fce6938df))
* run the instance tests on the microVM backend in KVM shards ([302f1e9](https://github.com/e6qu/sockerless-cloud/commit/302f1e944f8016b8ff0a861aa168c805685455f8))
* scale Cloud Run service instances on request concurrency ([#347](https://github.com/e6qu/sockerless-cloud/issues/347)) ([58ecf9d](https://github.com/e6qu/sockerless-cloud/commit/58ecf9db90693ef7a45e5e18b65fdfc69254f576))
* security groups, firewall rules and NSGs filter at the guest's tap ([e4e3305](https://github.com/e6qu/sockerless-cloud/commit/e4e330586ada20259c9ff8d13e0d94a982207b12))
* send every namespace workload's DNS to its cloud's resolver ([#317](https://github.com/e6qu/sockerless-cloud/issues/317)) ([60f7faf](https://github.com/e6qu/sockerless-cloud/commit/60f7faf136ba3e4c98897954f03ebcce6e3d6207))
* serve AWS Glue system logs and scale on ALB request counts ([#292](https://github.com/e6qu/sockerless-cloud/issues/292)) ([80db022](https://github.com/e6qu/sockerless-cloud/commit/80db022e27d361c2dded504dabee276a7a5c7a64))
* services reach each other through each other's APIs ([22e19b5](https://github.com/e6qu/sockerless-cloud/commit/22e19b5884303160511d4561fcf58632cb0396ad))
* start every simulator through a shared sim.Main sequence ([#316](https://github.com/e6qu/sockerless-cloud/issues/316)) ([c467861](https://github.com/e6qu/sockerless-cloud/commit/c467861906a352acd913eb73556938074bd1e06c))


### Bug Fixes

* adopt the AWS SDK batch and recover MySQL base backups with the binary log ([#282](https://github.com/e6qu/sockerless-cloud/issues/282)) ([5bd3571](https://github.com/e6qu/sockerless-cloud/commit/5bd3571ee98b7c0ac9f2d768ad4c4244b7506a7e))
* **aws:** expire Amazon S3 presigned URLs after X-Amz-Expires ([fb8dde4](https://github.com/e6qu/sockerless-cloud/commit/fb8dde4505b258623bdc21243d3ec7b4d9b2e9f7))
* **azure:** delete a resource group's resources as a long-running operation ([50cc727](https://github.com/e6qu/sockerless-cloud/commit/50cc7270f61dcefc8caa07c830e2f8b5f020a40b))
* **azure:** refuse requests under a missing or deleting resource group ([dd65384](https://github.com/e6qu/sockerless-cloud/commit/dd653846b571bcc3c7e5c7a5af9525efe7a17ab4))
* close and narrow open bugs across the AWS, Google Cloud and Azure simulators ([#351](https://github.com/e6qu/sockerless-cloud/issues/351)) ([14c1081](https://github.com/e6qu/sockerless-cloud/commit/14c10811a31386a05b9636e839b567b9b646d534))
* **gcp:** drop Cloud Run job log lines no container printed; Cosmos shard ([a62dff4](https://github.com/e6qu/sockerless-cloud/commit/a62dff4ad3ed657022158b66f88924f25f469f5f))
* give Dedicated Hosts their Price List properties and capacity ([#289](https://github.com/e6qu/sockerless-cloud/issues/289)) ([29f67d4](https://github.com/e6qu/sockerless-cloud/commit/29f67d4970c211ad936cbc1caf4171905a55c183))
* keep digest-pinned container images current against Docker Hub ([#291](https://github.com/e6qu/sockerless-cloud/issues/291)) ([71d927e](https://github.com/e6qu/sockerless-cloud/commit/71d927e42f61bb9c79d5a825f605f575f003b3e9))
* key-based GCP lists, per-service operations, deterministic tests ([bf4b812](https://github.com/e6qu/sockerless-cloud/commit/bf4b812f086d3650339766a471f0635c7f4b760c))
* key-based GCP page tokens, scoped operations, test projects, RDS renames ([fadb35a](https://github.com/e6qu/sockerless-cloud/commit/fadb35acf95e4b40cb7e79fb7bf324d04892a215))
* parallel-suite failures, int64 worker pool disk size, specs and docs ([7b89569](https://github.com/e6qu/sockerless-cloud/commit/7b89569d8dbd20fecf3672abbf704ba662c41989))
* per-Region load balancer hosted zones; deps; three CI flakes ([f09ffa9](https://github.com/e6qu/sockerless-cloud/commit/f09ffa9bcdfc206c601897e6a6e1b5ab4d5d6573))
* publish every workload port and wait on the guest's boot line ([#288](https://github.com/e6qu/sockerless-cloud/issues/288)) ([5c03a2e](https://github.com/e6qu/sockerless-cloud/commit/5c03a2e98d152e91ba82424584a5a987e3cb2f17))
* refuse an Amazon RDS create repeated while the first provisions ([#295](https://github.com/e6qu/sockerless-cloud/issues/295)) ([9fef299](https://github.com/e6qu/sockerless-cloud/commit/9fef2991ae133d099b96d15854794657e0c629be))
* role checks, loopback credentials, ALB rules, Container Apps scaling and revision rules ([#349](https://github.com/e6qu/sockerless-cloud/issues/349)) ([271c994](https://github.com/e6qu/sockerless-cloud/commit/271c994013bbb7a68324432330b29c17dcdbf375))
* service-owned S3 buckets, DISABLED Service Usage default, deterministic lock tests ([#300](https://github.com/e6qu/sockerless-cloud/issues/300)) ([184478f](https://github.com/e6qu/sockerless-cloud/commit/184478f1c2d96848e18a7fef7fe95386de996ac6))
* **sim:** report and retry a failed container log read ([#306](https://github.com/e6qu/sockerless-cloud/issues/306)) ([e6a0740](https://github.com/e6qu/sockerless-cloud/commit/e6a0740da4675f9c503c7dd90891f73881a338e3))
* take simulator images off Docker Hub and hold the snapshot capture in its test ([#286](https://github.com/e6qu/sockerless-cloud/issues/286)) ([ca5e757](https://github.com/e6qu/sockerless-cloud/commit/ca5e75704c90c8bf47fe3eba516a4bd4af929f96))
* task metadata, serial ports, site locks, and one base-image fetch per run ([#348](https://github.com/e6qu/sockerless-cloud/issues/348)) ([0843758](https://github.com/e6qu/sockerless-cloud/commit/08437588a9d101b84602f806f3441a3037932b01))

## [2.4.0](https://github.com/e6qu/sockerless-cloud/compare/v2.3.0...v2.4.0) (2026-10-11)


### Features

* forwarded-request headers and every ModifyDBInstance member ([d3c3a89](https://github.com/e6qu/sockerless-cloud/commit/d3c3a89784942910230b50c4611802f91fbba63b))

## [2.3.0](https://github.com/e6qu/sockerless-cloud/compare/v2.2.1...v2.3.0) (2026-10-10)


### Features

* **rds:** parameter catalogs, maintenance windows; CI pulls off Docker Hub ([ff8c8b3](https://github.com/e6qu/sockerless-cloud/commit/ff8c8b329480569ef004d4dc752f8ec250c47832))

## [2.2.1](https://github.com/e6qu/sockerless-cloud/compare/v2.2.0...v2.2.1) (2026-10-09)


### Bug Fixes

* **deps:** x/net v0.60.0 for GO-2026-6617; split slow CI shards; ECS targets ([e5120d3](https://github.com/e6qu/sockerless-cloud/commit/e5120d394be5515fe0d753e37f75c31767b48b71))

## [2.2.0](https://github.com/e6qu/sockerless-cloud/compare/v2.1.0...v2.2.0) (2026-10-09)


### Features

* **rds:** run read replicas and each engine version's own release ([#273](https://github.com/e6qu/sockerless-cloud/issues/273)) ([76d907d](https://github.com/e6qu/sockerless-cloud/commit/76d907d7549625be73a584f3ca58324ae1bc678a))

## [2.1.0](https://github.com/e6qu/sockerless-cloud/compare/v2.0.11...v2.1.0) (2026-10-07)


### Features

* **rds:** blue/green deployments provision and switch over instances ([d32c1f0](https://github.com/e6qu/sockerless-cloud/commit/d32c1f0c7cd2f4d2dc3736f53a1ab7898fa76e31))


### Bug Fixes

* abort cut-short forwards, sitecontainer env, Key Vault refresh ([ae6aae0](https://github.com/e6qu/sockerless-cloud/commit/ae6aae0170b8c2879a4c407f4c88d4f115af9b05))
* MariaDB restores, RDS IAM database users, sitecontainer inheritance ([5167d87](https://github.com/e6qu/sockerless-cloud/commit/5167d870786893fcc2c9c6a723ec12bd94280740))

## [2.0.11](https://github.com/e6qu/sockerless-cloud/compare/v2.0.10...v2.0.11) (2026-10-07)


### Bug Fixes

* Container Apps identities, Key Vault grants, fixture registries ([c9deff3](https://github.com/e6qu/sockerless-cloud/commit/c9deff3a472fe5e81a8948d1a216e9ed38d39417))

## [2.0.10](https://github.com/e6qu/sockerless-cloud/compare/v2.0.9...v2.0.10) (2026-10-07)


### Bug Fixes

* **azure:** authorize the Key Vault data plane and per-app identities ([499eaae](https://github.com/e6qu/sockerless-cloud/commit/499eaae531c2711eb0d3c84da730e1bba08022eb))
* **azure:** persistent /home, connection strings, stop and swap preview ([9c9fb73](https://github.com/e6qu/sockerless-cloud/commit/9c9fb732b46fe7c93e074da5c3ffb9873c396d9d))
* **azure:** resolve App Service Key Vault refs, deploy source control ([91184b7](https://github.com/e6qu/sockerless-cloud/commit/91184b77711a1c755428375fedf44924a4f74c12))
* **azure:** run App Service slots and swap them, and serve more of Kudu ([7503ef9](https://github.com/e6qu/sockerless-cloud/commit/7503ef9652c6941a2f1d0727739f5abcf65f6676))
* **gcp:** serve the Discovery directory, place metadata callers, route triggers ([8bbf6ae](https://github.com/e6qu/sockerless-cloud/commit/8bbf6aef19036e36c40f614a1b173d3a0c719863))

## [2.0.9](https://github.com/e6qu/sockerless-cloud/compare/v2.0.8...v2.0.9) (2026-10-06)


### Bug Fixes

* **aws:** twenty-third bug sweep across the AWS simulator ([6441b09](https://github.com/e6qu/sockerless-cloud/commit/6441b09e6564e7331474e6894f7d1489c7bfa306))

## [2.0.8](https://github.com/e6qu/sockerless-cloud/compare/v2.0.7...v2.0.8) (2026-10-06)


### Bug Fixes

* twentieth bug sweep and image build cache ([3363af8](https://github.com/e6qu/sockerless-cloud/commit/3363af8ce7411c20dfa814df874185788a5c15ae))
* twenty-first bug sweep and faster Google Cloud SDK tests ([45e3150](https://github.com/e6qu/sockerless-cloud/commit/45e3150ea6f89981a9aa38e7c2ed0807aed73d0e))
* twenty-second bug sweep across the simulators ([3d6833c](https://github.com/e6qu/sockerless-cloud/commit/3d6833c4e9f08ca337fe5024181af9c8405ead35))

## [2.0.7](https://github.com/e6qu/sockerless-cloud/compare/v2.0.6...v2.0.7) (2026-10-05)


### Bug Fixes

* eighteenth bug sweep across the simulators ([2d875d8](https://github.com/e6qu/sockerless-cloud/commit/2d875d85c644c12039c1282a9d7ffa9f901e8b5b))
* nineteenth bug sweep across the simulators ([5a5c244](https://github.com/e6qu/sockerless-cloud/commit/5a5c244b8ed0aff61c5d1372d7d8807bf3906c83))

## [2.0.6](https://github.com/e6qu/sockerless-cloud/compare/v2.0.5...v2.0.6) (2026-10-04)


### Bug Fixes

* seventeenth bug sweep across the simulators ([b807261](https://github.com/e6qu/sockerless-cloud/commit/b80726121b0934168ffa62959a797796557c5cd7))
* sixteenth bug sweep across the simulators ([0ba87be](https://github.com/e6qu/sockerless-cloud/commit/0ba87be45a75707095d9143707add6819f78fe8e))

## [2.0.5](https://github.com/e6qu/sockerless-cloud/compare/v2.0.4...v2.0.5) (2026-10-04)


### Bug Fixes

* fifteenth bug sweep across the simulators ([42422ac](https://github.com/e6qu/sockerless-cloud/commit/42422acf38c03d0c44036be9aee733bd4c2eb90b))

## [2.0.4](https://github.com/e6qu/sockerless-cloud/compare/v2.0.3...v2.0.4) (2026-10-04)


### Bug Fixes

* fourteenth bug sweep across the simulators ([e4c9827](https://github.com/e6qu/sockerless-cloud/commit/e4c98276cacd0c438033d1437b51e0e914c83377))

## [2.0.3](https://github.com/e6qu/sockerless-cloud/compare/v2.0.2...v2.0.3) (2026-10-03)


### Bug Fixes

* thirteenth bug sweep across the simulators ([9e9c65a](https://github.com/e6qu/sockerless-cloud/commit/9e9c65ae5a79af1d4dc9e33ba3050ec354748a8f))

## [2.0.2](https://github.com/e6qu/sockerless-cloud/compare/v2.0.1...v2.0.2) (2026-10-03)


### Bug Fixes

* eleventh bug sweep across the simulators ([ee6f080](https://github.com/e6qu/sockerless-cloud/commit/ee6f080a2fc60176b359cc0844546f5dfbde6db1))
* twelfth bug sweep across the simulators ([26ea72f](https://github.com/e6qu/sockerless-cloud/commit/26ea72f479a28740aca94d27a4e947575e293206))

## [2.0.1](https://github.com/e6qu/sockerless-cloud/compare/v2.0.0...v2.0.1) (2026-10-03)


### Bug Fixes

* eighth bug sweep across the simulators ([02f7970](https://github.com/e6qu/sockerless-cloud/commit/02f79707b727b6a974d88d139432240e55f10741))
* ninth bug sweep across the simulators ([79bf1cd](https://github.com/e6qu/sockerless-cloud/commit/79bf1cd9c7dace93f7489c12bb75b1dfccdb42df))

## [2.0.0](https://github.com/e6qu/sockerless-cloud/compare/v1.0.1...v2.0.0) (2026-10-02)


### ⚠ BREAKING CHANGES

* seventh bug sweep across the simulators

### Bug Fixes

* seventh bug sweep across the simulators ([a7f50a4](https://github.com/e6qu/sockerless-cloud/commit/a7f50a4af5e9c2c4cd798f6595c77795ac718616))

## [1.0.1](https://github.com/e6qu/sockerless-cloud/compare/v1.0.0...v1.0.1) (2026-10-01)


### Bug Fixes

* **scripts:** run the required-checks and single-open-PR gates on read access ([f9e0687](https://github.com/e6qu/sockerless-cloud/commit/f9e0687d44a80d5ab7b4489a3cfac811f89e2cc9))

## [1.0.0](https://github.com/e6qu/sockerless-cloud/compare/v0.33.8...v1.0.0) (2026-10-01)


### ⚠ BREAKING CHANGES

* sixth bug sweep across the simulators ([#230](https://github.com/e6qu/sockerless-cloud/issues/230))
* fifth bug sweep across the simulators ([#228](https://github.com/e6qu/sockerless-cloud/issues/228))

### Bug Fixes

* fifth bug sweep across the simulators ([#228](https://github.com/e6qu/sockerless-cloud/issues/228)) ([46d45fa](https://github.com/e6qu/sockerless-cloud/commit/46d45faedbab1fc340a891d169b8a6e1e2e706c2))
* sixth bug sweep across the simulators ([#230](https://github.com/e6qu/sockerless-cloud/issues/230)) ([f881233](https://github.com/e6qu/sockerless-cloud/commit/f881233b8f4e5f05f33aace41bbaf988b0bfa893))

## [0.33.8](https://github.com/e6qu/sockerless-cloud/compare/v0.33.7...v0.33.8) (2026-10-01)


### Bug Fixes

* fourth bug sweep across the simulators ([#225](https://github.com/e6qu/sockerless-cloud/issues/225)) ([d372a66](https://github.com/e6qu/sockerless-cloud/commit/d372a668a3da1f101762bcd080812f15a011b26f))

## [0.33.7](https://github.com/e6qu/sockerless-cloud/compare/v0.33.6...v0.33.7) (2026-09-30)


### Bug Fixes

* third bug sweep across the AWS, Azure and Google Cloud simulators ([#223](https://github.com/e6qu/sockerless-cloud/issues/223)) ([405e641](https://github.com/e6qu/sockerless-cloud/commit/405e641585627f24c6ca6c8ae861361c75fb2321))

## [0.33.6](https://github.com/e6qu/sockerless-cloud/compare/v0.33.5...v0.33.6) (2026-09-30)


### Bug Fixes

* Service Bus topic delivery on CI, Aurora engines, and a second bug sweep ([#221](https://github.com/e6qu/sockerless-cloud/issues/221)) ([8a52409](https://github.com/e6qu/sockerless-cloud/commit/8a5240981ec0264879b54e408a19e1984420d6cc))

## [0.33.5](https://github.com/e6qu/sockerless-cloud/compare/v0.33.4...v0.33.5) (2026-09-29)


### Bug Fixes

* close twenty open simulator bugs across AWS, Google Cloud and Azure ([#219](https://github.com/e6qu/sockerless-cloud/issues/219)) ([6b32ffe](https://github.com/e6qu/sockerless-cloud/commit/6b32ffe3c62f61ce7b396e15c2badfa1a2829965))

## [0.33.4](https://github.com/e6qu/sockerless-cloud/compare/v0.33.3...v0.33.4) (2026-09-29)


### Bug Fixes

* **aws:** DynamoDB key order, validation and secondary indexes; CI image fixes ([ebf67a5](https://github.com/e6qu/sockerless-cloud/commit/ebf67a5b944be2ae7e747764d7b01ff6680d0f5c))

## [0.33.3](https://github.com/e6qu/sockerless-cloud/compare/v0.33.2...v0.33.3) (2026-09-28)


### Bug Fixes

* **aws:** CBOR CloudWatch, S3 storage classes, faster DynamoDB, ECR, ECS reads ([42012bf](https://github.com/e6qu/sockerless-cloud/commit/42012bffb57fb8fff86b1f7a4e531261dfffb2e6))

## [0.33.2](https://github.com/e6qu/sockerless-cloud/compare/v0.33.1...v0.33.2) (2026-09-28)


### Bug Fixes

* **sim:** a shutdown names the background workers it waits on and times its phases ([#211](https://github.com/e6qu/sockerless-cloud/issues/211)) ([595e6c6](https://github.com/e6qu/sockerless-cloud/commit/595e6c62013f753f0cdce72176ef1c0f5a510f67))

## [0.33.1](https://github.com/e6qu/sockerless-cloud/compare/v0.33.0...v0.33.1) (2026-09-27)


### Bug Fixes

* **storage:** object contents out of store rows, one S3 conditional writer per object; adopt the newest dependencies ([#208](https://github.com/e6qu/sockerless-cloud/issues/208)) ([38af0a7](https://github.com/e6qu/sockerless-cloud/commit/38af0a7f00026aca79f0470ba4d6f4bfaf7fa493))

## [0.33.0](https://github.com/e6qu/sockerless-cloud/compare/v0.32.17...v0.33.0) (2026-09-27)


### Features

* serve Cloud Bigtable memory layers over gRPC, list object stores by key range, adopt the newest dependencies ([#206](https://github.com/e6qu/sockerless-cloud/issues/206)) ([7dc470c](https://github.com/e6qu/sockerless-cloud/commit/7dc470cf6501e7ff0fc1c1875280d33979fbfde5))

## [0.32.17](https://github.com/e6qu/sockerless-cloud/compare/v0.32.16...v0.32.17) (2026-09-25)


### Bug Fixes

* **specs:** refresh the rows the freshness run reported, not a second sample ([#202](https://github.com/e6qu/sockerless-cloud/issues/202)) ([ee74018](https://github.com/e6qu/sockerless-cloud/commit/ee74018a3fd8531617c483b42a392c36862da7ec))
* **storage:** conditional writes arbitrate, on Cloud Storage and Azure Blob Storage ([#204](https://github.com/e6qu/sockerless-cloud/issues/204)) ([986a531](https://github.com/e6qu/sockerless-cloud/commit/986a53159134753c06d6fd6278e1f6507b5d4eb8))

## [0.32.16](https://github.com/e6qu/sockerless-cloud/compare/v0.32.15...v0.32.16) (2026-09-20)


### Bug Fixes

* **sim:** report what the WAL checkpoint did, not a count that is always zero ([#199](https://github.com/e6qu/sockerless-cloud/issues/199)) ([0732562](https://github.com/e6qu/sockerless-cloud/commit/0732562fdde4deecaa1020164e7e8ea066bfeb26))

## [0.32.15](https://github.com/e6qu/sockerless-cloud/compare/v0.32.14...v0.32.15) (2026-09-18)


### Bug Fixes

* **sim:** bound the write-ahead log, and correct what fills it ([#195](https://github.com/e6qu/sockerless-cloud/issues/195)) ([246c6f6](https://github.com/e6qu/sockerless-cloud/commit/246c6f630b0541482b50366250fadd6ce938a216))

## [0.32.14](https://github.com/e6qu/sockerless-cloud/compare/v0.32.13...v0.32.14) (2026-09-18)


### Bug Fixes

* **sim:** a busy database ends a sweep, not the simulator ([#193](https://github.com/e6qu/sockerless-cloud/issues/193)) ([332b3cd](https://github.com/e6qu/sockerless-cloud/commit/332b3cdfe645b2b706ca30a17294a3c53a01a5bf))

## [0.32.13](https://github.com/e6qu/sockerless-cloud/compare/v0.32.12...v0.32.13) (2026-09-17)


### Bug Fixes

* **aws:** authorize the S3 control plane, enforce retention, and measure the condition keys the gate cannot build ([#191](https://github.com/e6qu/sockerless-cloud/issues/191)) ([1b69bf8](https://github.com/e6qu/sockerless-cloud/commit/1b69bf8f175ffd533740d0b0342c1fdd4a5165b2))

## [0.32.12](https://github.com/e6qu/sockerless-cloud/compare/v0.32.11...v0.32.12) (2026-09-17)


### Bug Fixes

* **aws:** sweep stopped tasks by the key they are stored under ([#189](https://github.com/e6qu/sockerless-cloud/issues/189)) ([9515e90](https://github.com/e6qu/sockerless-cloud/commit/9515e908cf0303906f305fddc37955823e75d7a9))

## [0.32.11](https://github.com/e6qu/sockerless-cloud/compare/v0.32.10...v0.32.11) (2026-09-17)


### Performance Improvements

* **aws:** the egress phase reports where its seconds go ([#187](https://github.com/e6qu/sockerless-cloud/issues/187)) ([5c1e2eb](https://github.com/e6qu/sockerless-cloud/commit/5c1e2eb04a9f594d43988b622ae5b619ec9162e6))

## [0.32.10](https://github.com/e6qu/sockerless-cloud/compare/v0.32.9...v0.32.10) (2026-09-16)


### Performance Improvements

* **aws:** a task start stops rebuilding network policy, and the data plane stops calling client disconnects bad gateways ([#185](https://github.com/e6qu/sockerless-cloud/issues/185)) ([7dee0ac](https://github.com/e6qu/sockerless-cloud/commit/7dee0ac92b340f3c139c32db1185b149a83aaef3))

## [0.32.9](https://github.com/e6qu/sockerless-cloud/compare/v0.32.8...v0.32.9) (2026-09-16)


### Performance Improvements

* **aws:** attribute a task start — VPC attach steps, and log events dated by the container ([#182](https://github.com/e6qu/sockerless-cloud/issues/182)) ([79a81f6](https://github.com/e6qu/sockerless-cloud/commit/79a81f63058add230de2c18c66052e3e17526354))

## [0.32.8](https://github.com/e6qu/sockerless-cloud/compare/v0.32.7...v0.32.8) (2026-09-16)


### Bug Fixes

* **test:** the AWS and Google Cloud CLI harnesses return stdout, not both streams merged ([#180](https://github.com/e6qu/sockerless-cloud/issues/180)) ([fbf7216](https://github.com/e6qu/sockerless-cloud/commit/fbf7216e18d5e2ebdc807e9e320d9d9443fe4f3c))

## [0.32.7](https://github.com/e6qu/sockerless-cloud/compare/v0.32.6...v0.32.7) (2026-09-15)


### Bug Fixes

* **aws:** ECS StopTask answers while the task is still stopping ([#178](https://github.com/e6qu/sockerless-cloud/issues/178)) ([e7b311f](https://github.com/e6qu/sockerless-cloud/commit/e7b311ff4fc735859b93036765e31084f2b853d0))

## [0.32.6](https://github.com/e6qu/sockerless-cloud/compare/v0.32.5...v0.32.6) (2026-09-15)


### Bug Fixes

* **aws:** DynamoDB items are served from memory and written through to SQLite ([#175](https://github.com/e6qu/sockerless-cloud/issues/175)) ([68df1b9](https://github.com/e6qu/sockerless-cloud/commit/68df1b9761df843bf810dba45c608b72ecff339d))

## [0.32.5](https://github.com/e6qu/sockerless-cloud/compare/v0.32.4...v0.32.5) (2026-09-15)


### Bug Fixes

* **aws:** DescribeTable serves cached usage figures instead of reading every item ([#173](https://github.com/e6qu/sockerless-cloud/issues/173)) ([35f476e](https://github.com/e6qu/sockerless-cloud/commit/35f476e20477fde578ceef85ce8879d5a9ddb69e))

## [0.32.4](https://github.com/e6qu/sockerless-cloud/compare/v0.32.3...v0.32.4) (2026-09-14)


### Bug Fixes

* DynamoDB deletes items past their TTL, release pull requests run no CI, and simulator images publish within the job ceiling ([#171](https://github.com/e6qu/sockerless-cloud/issues/171)) ([bac2b74](https://github.com/e6qu/sockerless-cloud/commit/bac2b7469c82ace442196f6011c64e3516653fac))

## [0.32.3](https://github.com/e6qu/sockerless-cloud/compare/v0.32.2...v0.32.3) (2026-09-14)


### Bug Fixes

* **aws:** DescribeTasks reports each container's image, digest and sizing, and the Route 53 resolver no longer defaults to mDNS's port ([#169](https://github.com/e6qu/sockerless-cloud/issues/169)) ([3d2487b](https://github.com/e6qu/sockerless-cloud/commit/3d2487b77eee1d65a8ab7f307bfbdf9667bc4113))

## [0.32.2](https://github.com/e6qu/sockerless-cloud/compare/v0.32.1...v0.32.2) (2026-09-14)


### Bug Fixes

* enforce DynamoDB provisioned throughput, commit the shared test harness, and re-read the open bugs ([#167](https://github.com/e6qu/sockerless-cloud/issues/167)) ([ac679a3](https://github.com/e6qu/sockerless-cloud/commit/ac679a3f7796b24c38b9d0d2460c120c75c05f1e))

## [0.32.1](https://github.com/e6qu/sockerless-cloud/compare/v0.32.0...v0.32.1) (2026-09-13)


### Bug Fixes

* **check-deps:** npm drift the baseline already carried is inherited, not the branch's ([#165](https://github.com/e6qu/sockerless-cloud/issues/165)) ([343bf01](https://github.com/e6qu/sockerless-cloud/commit/343bf010ed495e42b3eceeb44353df914b610406))

## [0.32.0](https://github.com/e6qu/sockerless-cloud/compare/v0.31.7...v0.32.0) (2026-09-13)


### Features

* **ecs:** RunTask refuses placement the host cannot fit, with the real failures[] shape ([#162](https://github.com/e6qu/sockerless-cloud/issues/162)) ([94d38f5](https://github.com/e6qu/sockerless-cloud/commit/94d38f5a52231bbf47e27eabf5616e25ebd6bb27))

## [0.31.7](https://github.com/e6qu/sockerless-cloud/compare/v0.31.6...v0.31.7) (2026-09-11)


### Bug Fixes

* **fuzz:** warm the fuzz-instrumented build so a batch stops compiling four times ([#157](https://github.com/e6qu/sockerless-cloud/issues/157)) ([d8dbf03](https://github.com/e6qu/sockerless-cloud/commit/d8dbf0343d6c80a0d93f2b1ce2eb9eb1c30272c0))

## [0.31.6](https://github.com/e6qu/sockerless-cloud/compare/v0.31.5...v0.31.6) (2026-09-10)


### Bug Fixes

* **fuzz:** bound each target's heap so the nightly stops killing its runner ([#155](https://github.com/e6qu/sockerless-cloud/issues/155)) ([90a95a2](https://github.com/e6qu/sockerless-cloud/commit/90a95a200e8f271829cb78cfa0b9ed1bf6b68490))

## [0.31.5](https://github.com/e6qu/sockerless-cloud/compare/v0.31.4...v0.31.5) (2026-09-10)


### Bug Fixes

* **sim:** the SFN fuzz target no longer parks on a Wait timer ([#151](https://github.com/e6qu/sockerless-cloud/issues/151)) ([7a77085](https://github.com/e6qu/sockerless-cloud/commit/7a77085371063f80176a6ce681f543f4c313a885))

## [0.31.4](https://github.com/e6qu/sockerless-cloud/compare/v0.31.3...v0.31.4) (2026-09-09)


### Bug Fixes

* **aws:** the netns tier resolves the container-host alias like every other tier ([#148](https://github.com/e6qu/sockerless-cloud/issues/148)) ([649d385](https://github.com/e6qu/sockerless-cloud/commit/649d385977e621a4ddf7c1f34f5588863e8d8681))

## [0.31.3](https://github.com/e6qu/sockerless-cloud/compare/v0.31.2...v0.31.3) (2026-09-08)


### Bug Fixes

* **aws:** a busy host port does not fail CreateListener ([#146](https://github.com/e6qu/sockerless-cloud/issues/146)) ([05e44d7](https://github.com/e6qu/sockerless-cloud/commit/05e44d7beffa6faf7a7e23bd4cf21803d180ab7f))

## [0.31.2](https://github.com/e6qu/sockerless-cloud/compare/v0.31.1...v0.31.2) (2026-09-08)


### Bug Fixes

* **aws:** a task's ingress filter is one nft transaction; stopped tasks are not group members ([#139](https://github.com/e6qu/sockerless-cloud/issues/139) part 2) ([#142](https://github.com/e6qu/sockerless-cloud/issues/142)) ([42b68ef](https://github.com/e6qu/sockerless-cloud/commit/42b68efc2b2986133a32a51061ccc55eddb84549))

## [0.31.1](https://github.com/e6qu/sockerless-cloud/compare/v0.31.0...v0.31.1) (2026-09-07)


### Bug Fixes

* **aws:** ECS task starts name their phases; simulator shards compile against their own warm cache ([#139](https://github.com/e6qu/sockerless-cloud/issues/139) part 1) ([#140](https://github.com/e6qu/sockerless-cloud/issues/140)) ([6448cdd](https://github.com/e6qu/sockerless-cloud/commit/6448cdd97c2a1555e907ca562e5fc763c76b61ea))

## [0.31.0](https://github.com/e6qu/sockerless-cloud/compare/v0.30.10...v0.31.0) (2026-09-07)


### Features

* **aws:** CodeBuild runs docker steps that push to this ECR, and the Lambda and ECS hosts pull from it ([#137](https://github.com/e6qu/sockerless-cloud/issues/137)) ([e52e45b](https://github.com/e6qu/sockerless-cloud/commit/e52e45bbad4697752372fbcc196fd18141b5d656))

## [0.30.10](https://github.com/e6qu/sockerless-cloud/compare/v0.30.9...v0.30.10) (2026-09-07)


### Bug Fixes

* the Lambda and ECS hosts run a pull-through-cache reference's upstream image, and the Functions host reads a site's declared bootstrap ([#134](https://github.com/e6qu/sockerless-cloud/issues/134)) ([1fc6160](https://github.com/e6qu/sockerless-cloud/commit/1fc6160103cf0b1f61004910f321f1a4f5a7245e))

## [0.30.9](https://github.com/e6qu/sockerless-cloud/compare/v0.30.8...v0.30.9) (2026-09-07)


### Bug Fixes

* **azure:** workload hosts pull with the registry credential the workload declares, and a build service names its registries outright ([#131](https://github.com/e6qu/sockerless-cloud/issues/131)) ([921118e](https://github.com/e6qu/sockerless-cloud/commit/921118ebff9182c8906f1aa0393f3be5fa095a09))

## [0.30.8](https://github.com/e6qu/sockerless-cloud/compare/v0.30.7...v0.30.8) (2026-09-06)


### Bug Fixes

* **gcp:** Cloud Build's docker steps run as the build's service account, and a bucket carries its default policy ([#128](https://github.com/e6qu/sockerless-cloud/issues/128)) ([d5b0aa6](https://github.com/e6qu/sockerless-cloud/commit/d5b0aa692587815b91a9cecf8a02d82175323533))

## [0.30.7](https://github.com/e6qu/sockerless-cloud/compare/v0.30.6...v0.30.7) (2026-09-06)


### Bug Fixes

* **aws:** an Amazon ECS task starts in its container definition's workingDirectory ([#126](https://github.com/e6qu/sockerless-cloud/issues/126)) ([62c486d](https://github.com/e6qu/sockerless-cloud/commit/62c486d5716f9539fcab5ff9d81a4fc7a8b6c2e7))

## [0.30.6](https://github.com/e6qu/sockerless-cloud/compare/v0.30.5...v0.30.6) (2026-09-06)


### Bug Fixes

* Google Cloud hosts pull as the service agent, the subnet reclaim spares live runs, and ACR serves the v2 catalog ([#124](https://github.com/e6qu/sockerless-cloud/issues/124)) ([3656fc3](https://github.com/e6qu/sockerless-cloud/commit/3656fc3fd8f6513494c3c92014eccb5debbe220a))

## [0.30.5](https://github.com/e6qu/sockerless-cloud/compare/v0.30.4...v0.30.5) (2026-09-06)


### Bug Fixes

* re-pin sim onto the release commit, lift the Fluent UI hold and restore the BUG-2977 entry ([#122](https://github.com/e6qu/sockerless-cloud/issues/122)) ([b5b6fe5](https://github.com/e6qu/sockerless-cloud/commit/b5b6fe5d4fd631ab84f9e7ad34d192c9ad5e9681))

## [0.30.4](https://github.com/e6qu/sockerless-cloud/compare/v0.30.3...v0.30.4) (2026-09-05)


### Bug Fixes

* **sim:** move the simulators onto one framework module and reconcile the drift between its copies ([#119](https://github.com/e6qu/sockerless-cloud/issues/119)) ([ef4567e](https://github.com/e6qu/sockerless-cloud/commit/ef4567e91da5b2b8c53a6d317bf676f77d5d557a))

## [0.30.3](https://github.com/e6qu/sockerless-cloud/compare/v0.30.2...v0.30.3) (2026-09-05)


### Bug Fixes

* **ci:** two quality gates could not fail and one hid a live panic ([#117](https://github.com/e6qu/sockerless-cloud/issues/117)) ([1695ffd](https://github.com/e6qu/sockerless-cloud/commit/1695ffd425fe0b4784cd3feb647a78bc9c860ddf))

## [0.30.2](https://github.com/e6qu/sockerless-cloud/compare/v0.30.1...v0.30.2) (2026-09-04)


### Bug Fixes

* bound the OIDC token exchange and ID-token verification in callback ([#115](https://github.com/e6qu/sockerless-cloud/issues/115)) ([937177a](https://github.com/e6qu/sockerless-cloud/commit/937177a4bcc4db42b06b855b7101b8415ae39718))

## [0.30.1](https://github.com/e6qu/sockerless-cloud/compare/v0.30.0...v0.30.1) (2026-09-04)


### Bug Fixes

* **azure:** read App Service process modules from the process, not from its PID ([#113](https://github.com/e6qu/sockerless-cloud/issues/113)) ([c7d17b9](https://github.com/e6qu/sockerless-cloud/commit/c7d17b93f87ae815bf8c5244eb999fd3629eb2ac))

## [0.30.0](https://github.com/e6qu/sockerless-cloud/compare/v0.29.0...v0.30.0) (2026-09-02)


### Features

* **sim:** serve the remaining slice surface across the three simulators ([#109](https://github.com/e6qu/sockerless-cloud/issues/109)) ([dc3b702](https://github.com/e6qu/sockerless-cloud/commit/dc3b7026be387e08cfece8abf22c2f302b8c93e8))

## [0.29.0](https://github.com/e6qu/sockerless-cloud/compare/v0.28.3...v0.29.0) (2026-08-30)


### Features

* **specs:** resolve composed routes so the surface tables show the whole surface ([#107](https://github.com/e6qu/sockerless-cloud/issues/107)) ([cc5669b](https://github.com/e6qu/sockerless-cloud/commit/cc5669bd01e8d2515e8be39c06ac80f008e67b9d))

## [0.28.3](https://github.com/e6qu/sockerless-cloud/compare/v0.28.2...v0.28.3) (2026-08-30)


### Bug Fixes

* preserve Amazon ECS rollout and Google monitoring auth state ([#105](https://github.com/e6qu/sockerless-cloud/issues/105)) ([5090491](https://github.com/e6qu/sockerless-cloud/commit/50904919a1ca26bbc36dca1611a0766953ff8f9a))

## [0.28.2](https://github.com/e6qu/sockerless-cloud/compare/v0.28.1...v0.28.2) (2026-08-29)


### Bug Fixes

* **specs:** compare each pin against the commit that touched its file, and hold a served method to a route that names it ([#103](https://github.com/e6qu/sockerless-cloud/issues/103)) ([386eba3](https://github.com/e6qu/sockerless-cloud/commit/386eba3d4ab01c4fc284228f354662f368a1ec0d))

## [0.28.1](https://github.com/e6qu/sockerless-cloud/compare/v0.28.0...v0.28.1) (2026-08-28)


### Bug Fixes

* **aws:** authorize a create against its resource type, and repair the installable build ([#101](https://github.com/e6qu/sockerless-cloud/issues/101)) ([465bf2b](https://github.com/e6qu/sockerless-cloud/commit/465bf2bee57ef566bfbf22cc99af1624d13f54ec))

## [0.28.0](https://github.com/e6qu/sockerless-cloud/compare/v0.27.0...v0.28.0) (2026-08-28)


### Features

* **sim:** serve four more document tails across Google Cloud and Azure ([#99](https://github.com/e6qu/sockerless-cloud/issues/99)) ([2834ff5](https://github.com/e6qu/sockerless-cloud/commit/2834ff5ae6335e12d647e42db02283d420c6c995))

## [0.27.0](https://github.com/e6qu/sockerless-cloud/compare/v0.26.0...v0.27.0) (2026-08-28)


### Features

* **gcp:** serve Firestore's document custom methods, and complete application observation ([#97](https://github.com/e6qu/sockerless-cloud/issues/97)) ([e8473d7](https://github.com/e6qu/sockerless-cloud/commit/e8473d7028fcd4477cb0215090402ecd864f2a02))

## [0.26.0](https://github.com/e6qu/sockerless-cloud/compare/v0.25.0...v0.26.0) (2026-08-28)


### Features

* **gcp:** serve Cloud Build whole ([#95](https://github.com/e6qu/sockerless-cloud/issues/95)) ([f15a52f](https://github.com/e6qu/sockerless-cloud/commit/f15a52f6e548e0cb5840ca10706e32de567fa9ab))

## [0.25.0](https://github.com/e6qu/sockerless-cloud/compare/v0.24.0...v0.25.0) (2026-08-28)


### Features

* **gcp:** serve Cloud Logging and Artifact Registry whole ([#93](https://github.com/e6qu/sockerless-cloud/issues/93)) ([9403079](https://github.com/e6qu/sockerless-cloud/commit/940307950e18ee5dca5096e94f788688413743b5))

## [0.24.0](https://github.com/e6qu/sockerless-cloud/compare/v0.23.2...v0.24.0) (2026-08-28)


### Features

* **gcp:** serve the remaining tails, document by document ([#91](https://github.com/e6qu/sockerless-cloud/issues/91)) ([cfa5eb9](https://github.com/e6qu/sockerless-cloud/commit/cfa5eb9fe9ca39d5263176fd85af701d9662a097))

## [0.23.2](https://github.com/e6qu/sockerless-cloud/compare/v0.23.1...v0.23.2) (2026-08-27)


### Bug Fixes

* **sim:** a simulator does not outlive the test that started it ([#88](https://github.com/e6qu/sockerless-cloud/issues/88)) ([2cab18d](https://github.com/e6qu/sockerless-cloud/commit/2cab18dfb633403aaec185569261b7b02f79bded))

## [0.23.1](https://github.com/e6qu/sockerless-cloud/compare/v0.23.0...v0.23.1) (2026-08-27)


### Bug Fixes

* **gcp:** parse orderBy by splitting the entry, not trimming a suffix ([#87](https://github.com/e6qu/sockerless-cloud/issues/87)) ([d4a266a](https://github.com/e6qu/sockerless-cloud/commit/d4a266aa3bff55fce7661a28e6a619628ee57b69))

## [0.23.0](https://github.com/e6qu/sockerless-cloud/compare/v0.22.0...v0.23.0) (2026-08-26)


### Features

* **gcp:** close the gRPC coverage gaps — 210 of 213 methods served ([#84](https://github.com/e6qu/sockerless-cloud/issues/84)) ([81c46a7](https://github.com/e6qu/sockerless-cloud/commit/81c46a7104d71f577a53681d5bdcd33701da7a92))

## [0.22.0](https://github.com/e6qu/sockerless-cloud/compare/v0.21.0...v0.22.0) (2026-08-26)


### Features

* **gcp,azure:** serve the implementable tails, and fix what serving them exposed ([#81](https://github.com/e6qu/sockerless-cloud/issues/81)) ([93392f8](https://github.com/e6qu/sockerless-cloud/commit/93392f8a6e908f3dd301e475efceb21f2e315cda))

## [0.21.0](https://github.com/e6qu/sockerless-cloud/compare/v0.20.0...v0.21.0) (2026-08-25)


### Features

* **gcp:** Google Cloud Billing fully served — 36 of 36 ([#79](https://github.com/e6qu/sockerless-cloud/issues/79)) ([fb07e2f](https://github.com/e6qu/sockerless-cloud/commit/fb07e2f2f94d08dba0ea7d066c32c05b97425ebe))

## [0.20.0](https://github.com/e6qu/sockerless-cloud/compare/v0.19.0...v0.20.0) (2026-08-25)


### Features

* **gates:** drift locks for all three clouds, honest AWS gates, and Azure PostgreSQL stops faking ([#77](https://github.com/e6qu/sockerless-cloud/issues/77)) ([ddb0b66](https://github.com/e6qu/sockerless-cloud/commit/ddb0b6666e8b5a17ecce16e88dcfcbae1bf43a44))

## [0.19.0](https://github.com/e6qu/sockerless-cloud/compare/v0.18.1...v0.19.0) (2026-08-25)


### Features

* **aws:** the IAM derivation ratchet reaches 1,758 — copies authorize both ends, tags read the id's prefix, associations resolve through state ([#75](https://github.com/e6qu/sockerless-cloud/issues/75)) ([f867091](https://github.com/e6qu/sockerless-cloud/commit/f867091a0ee069280304828d8256af80ff3105d7))

## [0.18.1](https://github.com/e6qu/sockerless-cloud/compare/v0.18.0...v0.18.1) (2026-08-25)


### Performance Improvements

* the store-scan floor reaches zero — the last seven exemptions were conversions after all ([#73](https://github.com/e6qu/sockerless-cloud/issues/73)) ([b061fe3](https://github.com/e6qu/sockerless-cloud/commit/b061fe365faeaea1058262e549661d3609a5861a))

## [0.18.0](https://github.com/e6qu/sockerless-cloud/compare/v0.17.0...v0.18.0) (2026-08-25)


### Features

* **gcp/azure:** database data planes for Cloud SQL and Azure PostgreSQL, and backups that carry the data ([#71](https://github.com/e6qu/sockerless-cloud/issues/71)) ([5a70f9e](https://github.com/e6qu/sockerless-cloud/commit/5a70f9e1f18ac0f102f9edcc34d7752e532ae95e))

## [0.17.0](https://github.com/e6qu/sockerless-cloud/compare/v0.16.0...v0.17.0) (2026-08-24)


### Features

* **aws:** close the model drift — 42 operations AWS added since implementation ([#69](https://github.com/e6qu/sockerless-cloud/issues/69)) ([4f3895c](https://github.com/e6qu/sockerless-cloud/commit/4f3895c95b496a16dcb0d2b68823a65dcb42d3d1))

## [0.16.0](https://github.com/e6qu/sockerless-cloud/compare/v0.15.0...v0.16.0) (2026-08-24)


### Features

* **aws:** implement ECS deployment lifecycle hooks, and close the open-bug sweep ([#67](https://github.com/e6qu/sockerless-cloud/issues/67)) ([5ec2787](https://github.com/e6qu/sockerless-cloud/commit/5ec2787fd0bd01e2a6da88b023c25abd7f27c470))

## [0.15.0](https://github.com/e6qu/sockerless-cloud/compare/v0.14.0...v0.15.0) (2026-08-24)


### Features

* **aws/iam:** derive the ECS daemon and Express Mode resources ([#65](https://github.com/e6qu/sockerless-cloud/issues/65)) ([b6cae9c](https://github.com/e6qu/sockerless-cloud/commit/b6cae9cbd04497f9691bfec5e9be60392a222e57))

## [0.14.0](https://github.com/e6qu/sockerless-cloud/compare/v0.13.4...v0.14.0) (2026-08-23)


### Features

* **aws/iam:** derive the CloudWatch Logs resources that name themselves ([#63](https://github.com/e6qu/sockerless-cloud/issues/63)) ([abcb75a](https://github.com/e6qu/sockerless-cloud/commit/abcb75ac4d71dd6a8270d3d71891b103866324eb))

## [0.13.4](https://github.com/e6qu/sockerless-cloud/compare/v0.13.3...v0.13.4) (2026-08-23)


### Bug Fixes

* **aws/ecs:** publish every deployment event with the state it records ([#61](https://github.com/e6qu/sockerless-cloud/issues/61)) ([49c9c8d](https://github.com/e6qu/sockerless-cloud/commit/49c9c8d4518d854c996e8ec46cc7f68442725945))

## [0.13.3](https://github.com/e6qu/sockerless-cloud/compare/v0.13.2...v0.13.3) (2026-08-22)


### Performance Improvements

* answer a parent's children from an index, not a scan of every row ([#59](https://github.com/e6qu/sockerless-cloud/issues/59)) ([8cb2fd3](https://github.com/e6qu/sockerless-cloud/commit/8cb2fd39a535b3138a4568cb50f1b963ee3b55da))

## [0.13.2](https://github.com/e6qu/sockerless-cloud/compare/v0.13.1...v0.13.2) (2026-08-20)


### Bug Fixes

* **ci:** attribute dependency drift, so a branch answers for its own pins ([#56](https://github.com/e6qu/sockerless-cloud/issues/56)) ([110d03d](https://github.com/e6qu/sockerless-cloud/commit/110d03d2d9c872d0c7c4f503bbf030c1ff9962c9))

## [0.13.1](https://github.com/e6qu/sockerless-cloud/compare/v0.13.0...v0.13.1) (2026-08-20)


### Bug Fixes

* **azure/web:** run the azurerm backup crash to ground, and make the scan floor measure a real class ([#54](https://github.com/e6qu/sockerless-cloud/issues/54)) ([e544e33](https://github.com/e6qu/sockerless-cloud/commit/e544e33656c2ec390d46caf10aef813831a65e49))

## [0.13.0](https://github.com/e6qu/sockerless-cloud/compare/v0.12.6...v0.13.0) (2026-08-20)


### Features

* **azure/storage:** authorize every storage data-plane request, and create a network's inline subnets ([#52](https://github.com/e6qu/sockerless-cloud/issues/52)) ([b391232](https://github.com/e6qu/sockerless-cloud/commit/b391232cf1843e7860322a042e3b30cf9414f9a2))

## [0.12.6](https://github.com/e6qu/sockerless-cloud/compare/v0.12.5...v0.12.6) (2026-08-20)


### Bug Fixes

* close nine registry, Cosmos DB and workload-collection bugs, and give the freshness run somewhere to land ([#50](https://github.com/e6qu/sockerless-cloud/issues/50)) ([d651b44](https://github.com/e6qu/sockerless-cloud/commit/d651b448bb2b5936eb20fd699ed3c6ff8ea127c3))

## [0.12.5](https://github.com/e6qu/sockerless-cloud/compare/v0.12.4...v0.12.5) (2026-08-19)


### Bug Fixes

* pair every read lock with RUnlock, index the request paths that scanned a store, and hold the race count at zero ([#48](https://github.com/e6qu/sockerless-cloud/issues/48)) ([b4fd1f3](https://github.com/e6qu/sockerless-cloud/commit/b4fd1f3db35ed3df49c12202bc06cefb211a32e5))

## [0.12.4](https://github.com/e6qu/sockerless-cloud/compare/v0.12.3...v0.12.4) (2026-08-19)


### Performance Improvements

* **aws/dynamodb:** stripe the item lock, publish items copy-on-write, and end every background worker ([#45](https://github.com/e6qu/sockerless-cloud/issues/45)) ([bd6b1c5](https://github.com/e6qu/sockerless-cloud/commit/bd6b1c597e4ea89ca98976866780b5ecb9553e53))

## [0.12.3](https://github.com/e6qu/sockerless-cloud/compare/v0.12.2...v0.12.3) (2026-08-18)


### Bug Fixes

* refuse the three inputs the nightly fuzz run found the parsers accepting ([#42](https://github.com/e6qu/sockerless-cloud/issues/42)) ([1339496](https://github.com/e6qu/sockerless-cloud/commit/1339496bee98bc6e2dabda55e1f03aa45d13f2f4))

## [0.12.2](https://github.com/e6qu/sockerless-cloud/compare/v0.12.1...v0.12.2) (2026-08-18)


### Bug Fixes

* **aws/dynamodb:** copy scanned items a batch at a time, not one lock each ([#39](https://github.com/e6qu/sockerless-cloud/issues/39)) ([b3c4ae6](https://github.com/e6qu/sockerless-cloud/commit/b3c4ae6711661ed4d9c45bfc12f62146ff7949f9))


### Performance Improvements

* **aws/dynamodb:** read the partition a Query addresses, not the whole table ([#38](https://github.com/e6qu/sockerless-cloud/issues/38)) ([6ee2d0c](https://github.com/e6qu/sockerless-cloud/commit/6ee2d0ce7c6c6db99087d1652741c872ddd8cc31))

## [0.12.1](https://github.com/e6qu/sockerless-cloud/compare/v0.12.0...v0.12.1) (2026-08-17)


### Bug Fixes

* **aws/ecs:** answer a service describe from state, and serve App Service Environments and detectors ([#31](https://github.com/e6qu/sockerless-cloud/issues/31)) ([36a8114](https://github.com/e6qu/sockerless-cloud/commit/36a81145cbb0d92181cac055c42367e0c10d5094))

## [0.12.0](https://github.com/e6qu/sockerless-cloud/compare/v0.11.0...v0.12.0) (2026-08-16)


### Features

* back App Service backups with real Blob storage, and let a real engine log in to the registry ([#28](https://github.com/e6qu/sockerless-cloud/issues/28)) ([829a350](https://github.com/e6qu/sockerless-cloud/commit/829a35074e3feb7dc55ee7c0d45f2642f0f8c56e))

## [0.11.0](https://github.com/e6qu/sockerless-cloud/compare/v0.10.1...v0.11.0) (2026-08-16)


### Features

* authenticate every registry and data plane, and move twenty-nine Azure families ([#25](https://github.com/e6qu/sockerless-cloud/issues/25)) ([b52cc80](https://github.com/e6qu/sockerless-cloud/commit/b52cc80edf4791e1c80af4397a7f21a26f48142f))

## [0.10.1](https://github.com/e6qu/sockerless-cloud/compare/v0.10.0...v0.10.1) (2026-08-15)


### Bug Fixes

* **aws/ec2:** capture snapshot data behind the response, not inside it ([#23](https://github.com/e6qu/sockerless-cloud/issues/23)) ([c06550c](https://github.com/e6qu/sockerless-cloud/commit/c06550cb44f340b6e8ffd13d75ec65d7a80c483f))

## [0.10.0](https://github.com/e6qu/sockerless-cloud/compare/v0.9.2...v0.10.0) (2026-08-15)


### Features

* authenticate the registry and publish data planes, and gate engine readiness ([#21](https://github.com/e6qu/sockerless-cloud/issues/21)) ([91568d7](https://github.com/e6qu/sockerless-cloud/commit/91568d72af636790955458cf0936b5f02a65a27c))

## [0.9.2](https://github.com/e6qu/sockerless-cloud/compare/v0.9.1...v0.9.2) (2026-08-15)


### Bug Fixes

* **aws/ecs:** restore managed-EBS snapshots off the RunTask request path ([#19](https://github.com/e6qu/sockerless-cloud/issues/19)) ([3cd009f](https://github.com/e6qu/sockerless-cloud/commit/3cd009fbecb02b27ec7163b09f4436cc5fd3515a))

## [0.9.1](https://github.com/e6qu/sockerless-cloud/compare/v0.9.0...v0.9.1) (2026-08-15)


### Bug Fixes

* sweep the locally actionable bugs across both simulators ([#17](https://github.com/e6qu/sockerless-cloud/issues/17)) ([c249ede](https://github.com/e6qu/sockerless-cloud/commit/c249ede3675f99b20e5b656da70fa0d6ae326424))

## [0.9.0](https://github.com/e6qu/sockerless-cloud/compare/v0.8.0...v0.9.0) (2026-08-14)


### Features

* back Spanner admin with the real engine, and answer the resource list for real ([#15](https://github.com/e6qu/sockerless-cloud/issues/15)) ([418e0c8](https://github.com/e6qu/sockerless-cloud/commit/418e0c8482f25e9a27b27a55ac2727cda08ace9a))

## [0.8.0](https://github.com/e6qu/sockerless-cloud/compare/v0.7.0...v0.8.0) (2026-08-14)


### Features

* complete Cloud Run v1 and move Key Vaults between resource groups ([#13](https://github.com/e6qu/sockerless-cloud/issues/13)) ([1a59bde](https://github.com/e6qu/sockerless-cloud/commit/1a59bdea34079d31e6de2840899b08222d58d5e8))

## [0.7.0](https://github.com/e6qu/sockerless-cloud/compare/v0.6.0...v0.7.0) (2026-08-13)


### Features

* **azure:** complete App Service networking and dispatch resource moves per provider ([#11](https://github.com/e6qu/sockerless-cloud/issues/11)) ([5d26652](https://github.com/e6qu/sockerless-cloud/commit/5d2665236c8f067d19034839e7d573d2e6c0d787))

## [0.6.0](https://github.com/e6qu/sockerless-cloud/compare/v0.5.0...v0.6.0) (2026-08-13)


### Features

* **azure:** real certificates, DNS-truthful hostnames, real resource moves ([#9](https://github.com/e6qu/sockerless-cloud/issues/9)) ([3ef1917](https://github.com/e6qu/sockerless-cloud/commit/3ef19175b0c27103de5f4300fc3208b61eb64915))

## [0.5.0](https://github.com/e6qu/sockerless-cloud/compare/v0.4.0...v0.5.0) (2026-08-13)


### Features

* **azure:** load-bearing Functions keys, real WebJobs, real deployments ([#7](https://github.com/e6qu/sockerless-cloud/issues/7)) ([569502a](https://github.com/e6qu/sockerless-cloud/commit/569502abe39c0f73b32e3939629ba973b8bf22f6))

## [0.4.0](https://github.com/e6qu/sockerless-cloud/compare/v0.3.0...v0.4.0) (2026-08-13)


### Features

* coexist same-CIDR VPCs and complete the Static Web Apps family ([#5](https://github.com/e6qu/sockerless-cloud/issues/5)) ([665ba68](https://github.com/e6qu/sockerless-cloud/commit/665ba6820fc7162ce87a0b533964b3f2923ef2d4))

## [0.3.0](https://github.com/e6qu/sockerless-cloud/compare/v0.2.0...v0.3.0) (2026-08-13)


### Features

* widen the App Service surface, close the derivation tail, gate release titles ([#3](https://github.com/e6qu/sockerless-cloud/issues/3)) ([e24c797](https://github.com/e6qu/sockerless-cloud/commit/e24c79745d19fee6362536d8a494b501b60ac127))

## [0.2.0](https://github.com/e6qu/sockerless-cloud/compare/v0.1.0...v0.2.0) (2026-08-11)


### Features

* release with exactly one tag per version via release-please ([e94dd53](https://github.com/e6qu/sockerless-cloud/commit/e94dd538037a7358ab66ba2e534338d25086074d))
