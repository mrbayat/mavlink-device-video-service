
## Getting started

To make it easy for you to get started with GitLab, here's a list of recommended next steps.

Already a pro? Just edit this README.md and make it your own. Want to make it easy? [Use the template at the bottom](#editing-this-readme)!

## Add your files

* [Create](https://docs.gitlab.com/user/project/repository/web_editor/#create-a-file) or [upload](https://docs.gitlab.com/user/project/repository/web_editor/#upload-a-file) files
* [Add files using the command line](https://docs.gitlab.com/topics/git/add_files/#add-files-to-a-git-repository) or push an existing Git repository with the following command:

```
cd existing_repo
git remote add origin https://hamgit.ir/matfa-software-project/mission-planner-group/mavlink-router-group/mavlink-device-video-service.git
git branch -M main
git push -uf origin main
```

## Integrate with your tools

* [Set up project integrations](https://hamgit.ir/matfa-software-project/mission-planner-group/mavlink-router-group/mavlink-device-video-service/-/settings/integrations)

## Collaborate with your team

* [Invite team members and collaborators](https://docs.gitlab.com/user/project/members/)
* [Create a new merge request](https://docs.gitlab.com/user/project/merge_requests/creating_merge_requests/)
* [Automatically close issues from merge requests](https://docs.gitlab.com/user/project/issues/managing_issues/#closing-issues-automatically)
* [Enable merge request approvals](https://docs.gitlab.com/user/project/merge_requests/approvals/)
* [Set auto-merge](https://docs.gitlab.com/user/project/merge_requests/auto_merge/)

## Test and Deploy

Use the built-in continuous integration in GitLab.

* [Get started with GitLab CI/CD](https://docs.gitlab.com/ci/quick_start/)
* [Analyze your code for known vulnerabilities with Static Application Security Testing (SAST)](https://docs.gitlab.com/user/application_security/sast/)
* [Deploy to Kubernetes, Amazon EC2, or Amazon ECS using Auto Deploy](https://docs.gitlab.com/topics/autodevops/requirements/)
* [Use pull-based deployments for improved Kubernetes management](https://docs.gitlab.com/user/clusters/agent/)
* [Set up protected environments](https://docs.gitlab.com/ci/environments/protected_environments/)

***

# Editing this README

When you're ready to make this README your own, just edit this file and use the handy template below (or feel free to structure it however you want - this is just a starting point!). Thanks to [makeareadme.com](https://www.makeareadme.com/) for this template.

## Suggestions for a good README

Every project is different, so consider which of these sections apply to yours. The sections used in the template are suggestions for most open source projects. Also keep in mind that while a README can be too long and detailed, too long is better than too short. If you think your README is too long, consider utilizing another form of documentation rather than cutting out information.

## Name
Choose a self-explaining name for your project.

## Description
Let people know what your project can do specifically. Provide context and add a link to any reference visitors might be unfamiliar with. A list of Features or a Background subsection can also be added here. If there are alternatives to your project, this is a good place to list differentiating factors.

## Badges
On some READMEs, you may see small images that convey metadata, such as whether or not all the tests are passing for the project. You can use Shields to add some to your README. Many services also have instructions for adding a badge.

## Visuals
Depending on what you are making, it can be a good idea to include screenshots or even a video (you'll frequently see GIFs rather than actual videos). Tools like ttygif can help, but check out Asciinema for a more sophisticated method.

## Installation
Within a particular ecosystem, there may be a common way of installing things, such as using Yarn, NuGet, or Homebrew. However, consider the possibility that whoever is reading your README is a novice and would like more guidance. Listing specific steps helps remove ambiguity and gets people to using your project as quickly as possible. If it only runs in a specific context like a particular programming language version or operating system or has dependencies that have to be installed manually, also add a Requirements subsection.

## Usage
Use examples liberally, and show the expected output if you can. It's helpful to have inline the smallest example of usage that you can demonstrate, while providing links to more sophisticated examples if they are too long to reasonably include in the README.

## Support
Tell people where they can go to for help. It can be any combination of an issue tracker, a chat room, an email address, etc.

## Roadmap
If you have ideas for releases in the future, it is a good idea to list them in the README.

## Contributing
State if you are open to contributions and what your requirements are for accepting them.

For people who want to make changes to your project, it's helpful to have some documentation on how to get started. Perhaps there is a script that they should run or some environment variables that they need to set. Make these steps explicit. These instructions could also be useful to your future self.

You can also document commands to lint the code or run tests. These steps help to ensure high code quality and reduce the likelihood that the changes inadvertently break something. Having instructions for running tests is especially helpful if it requires external setup, such as starting a Selenium server for testing in a browser.

## Authors and acknowledgment
Show your appreciation to those who have contributed to the project.

## License
For open source projects, say how it is licensed.

## Project status
If you have run out of energy or time for your project, put a note at the top of the README saying that development has slowed down or stopped completely. Someone may choose to fork your project or volunteer to step in as a maintainer or owner, allowing your project to keep going. You can also make an explicit request for maintainers.
=======
Phase 1 skeleton of the **Video Service** (ARCHITECTURE §6): MediaMTX for SRT ingest + WebRTC egress, plus a minimal Go **video-control** sidecar (health / ready / stream list).

This is the permanent home for what Phase 0 prototyped under `mavlink-device-agent-service/tools/video-spike/srt-push/`.

## Ports

| Port | Proto | Exposed to | Purpose |
|---|---|---|---|
| **8890** | UDP | host / field | SRT ingest (Pi publishes here) |
| **8889** | TCP | host / LAN | WebRTC / WHEP HTTP |
| **8189** | UDP | host / LAN | WebRTC ICE (single UDP port) |
| **8088** | TCP | **127.0.0.1 only** | video-control HTTP (`/healthz`, `/readyz`, `/v1/streams`) |
| **9997** | TCP | **127.0.0.1 only** | MediaMTX Control API |
| **9998** | TCP | **127.0.0.1 only** | MediaMTX metrics |

## How to run (Mac Docker Desktop)

```bash
export MTX_WEBRTCADDITIONALHOSTS="$(ipconfig getifaddr en0)"
make up          # builds video-control, starts both containers
make smoke       # automatic PASS/FAIL (ffmpeg SRT publish + negative path + readyz)
make logs
make down
```

Unit tests / vet:

```bash
make test
make vet
```

## Point the Pi at this service

DEV auth is `authMethod: internal` with user `any` (anonymous allowed). **No credentials are required.** Use the same Phase 0 streamid:

```bash
./stream-srt.sh \
  --res 1280x720@30 \
  --bitrate 2500000 \
  --addr <MAC_LAN_IP>:8890 \
  --streamid publish:dm/<dm_link_id>/cam0 \
  --latency 120
```

If you later add a named user/password (not Phase 1), SRT credentials append as:

```text
publish:<path>:<user>:<pass>
```

example: `publish:dm/<id>/cam0:myuser:mypass`

Watch in a browser **on the Mac** (WebRTC without HTTPS only works on `localhost`):

```text
http://localhost:8889/dm/<dm_link_id>/cam0
```

Browsers require **HTTPS** for WebRTC except on `localhost`. Production WHEP must sit behind TLS (later phase).

## Path policy

Only paths matching `^dm/[A-Za-z0-9_-]{1,64}/cam[0-9]{1,2}$` are accepted. There is **no** `all_others` catch-all.

## MediaMTX image

Pinned: **`bluenviron/mediamtx:1.21.4`** (never `latest`).

| Arch (manifest) | Present |
|---|---|
| linux/amd64 | yes |
| linux/arm64 | yes (native on Apple Silicon) |
| linux/arm/v7 | yes |
| linux/arm/v6 | yes |

### Config keys changed vs Phase 0 / 1.12.2

| Key | 1.12.2 | 1.21.4 |
|---|---|---|
| WebRTC CORS | `webrtcAllowOrigin: "*"` (singular string) | `webrtcAllowOrigins: ["*"]` (plural array) |
| MoQ | not present / unused | `moq: false` (defaults **on** in 1.21.x; disabled here) |
| Path timeout | `sourceOnDemandStartTimeout` on publisher path | removed (only meaningful with `sourceOnDemand: true`) |

Unchanged and still valid: `authMethod` / `authInternalUsers`, `api`/`metrics`, `writeQueueSize`, `readTimeout`/`writeTimeout`, `rtsp`/`rtmp`/`hls`/`playback` off, `srt`/`webrtc` listeners, regex `paths`.

Readiness: the official image has **no wget/curl**, so MediaMTX has **no compose healthcheck**. Use `GET http://127.0.0.1:8088/readyz` (video-control probes the Control API).

## Not yet implemented

- Auth via `authMethod: http` / mTLS tokens (Phase 6)
- Kafka policy / presence / recording / settings events (Phases 6–9)
- MinIO recording + playback API (Phase 9)
- MediaMTX hooks (`runOn*`) (Phase 7/9)
- TLS / HTTPS for WHEP in production
- Multi-node HA (after Phase 11)

`/v1/streams` is **dev/debug only** and has **no authentication** in Phase 1.
