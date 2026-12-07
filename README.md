<br>
<p align="center">
  <a href="https://www.devsy.sh">
    <picture width="500">
      <source media="(prefers-color-scheme: dark)" srcset="sites/docs-devsy-sh/public/docs/media/devsy-dark.png">
      <img alt="Devsy wordmark" width="500" src="sites/docs-devsy-sh/public/docs/media/devsy.png">
    </picture>
  </a>
</p>

Devsy gives teams and their AI coding agents separate workspaces built from one standard definition. Workspaces run on Docker, Kubernetes, cloud providers, and SSH remote hosts.

Local external providers keep their configured runtime options when you use `devsy workspace up --disable-daemon`, including when a host secret has the same environment name. Provider options stay out of the workspace agent payload in this mode. Workspace logs use the configured runtime options as well.

<table align="center">
<tr>
<td><b>Website</b></td>
<td><a href="https://www.devsy.sh">https://www.devsy.sh</a></td>
</tr>
<tr>
<td><b>Quickstart</b></td>
<td><a href="https://www.devsy.sh/docs/getting-started/install">https://www.devsy.sh/docs/getting-started/install</a></td>
</tr>
<tr>
<td><b>Documentation</b></td>
<td><a href="https://www.devsy.sh/docs/what-is-devsy">https://www.devsy.sh/docs/what-is-devsy</a></td>
</tr>
<tr>
<td><b>DevPod migration</b></td>
<td><a href="https://www.devsy.sh/docs/getting-started/migrate-from-devpod">https://www.devsy.sh/docs/getting-started/migrate-from-devpod</a></td>
</tr>
<tr>
<td><b>Provider compatibility</b></td>
<td><a href="https://www.devsy.sh/docs/managing-providers/provider-compatibility">https://www.devsy.sh/docs/managing-providers/provider-compatibility</a></td>
</tr>
<tr>
<td><b>Repository</b></td>
<td><a href="https://github.com/devsy-org/devsy">https://github.com/devsy-org/devsy</a></td>
</tr>
</table>

![Devsy Flow](sites/docs-devsy-sh/public/docs/media/devsy-flow.gif)

<h2 align="center">Downloads</h2>

<p>
Devsy has a desktop app and a command-line tool.
See the <a href="https://devsy.sh/docs/getting-started/install">Devsy Docs</a> for install steps.
</p>

<table align="center" width="80%">
<tr>
<td width="50%" valign="top">

<h3>Desktop application</h3>

<table>
<tr>
<th>Platform</th>
<th>Architecture</th>
<th>Download</th>
</tr>
<tr>
<td><b>macOS</b></td>
<td>Apple Silicon (ARM64)</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/Devsy_mac_arm64.dmg"><img src="https://img.shields.io/badge/Download-DMG-blue?style=flat-square&logo=apple" alt="macOS ARM64"></a></td>
</tr>
<tr>
<td><b>macOS</b></td>
<td>Intel (x64)</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/Devsy_mac_x64.dmg"><img src="https://img.shields.io/badge/Download-DMG-blue?style=flat-square&logo=apple" alt="macOS x64"></a></td>
</tr>
<tr>
<td><b>Windows</b></td>
<td>x64 (Installer)</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/Devsy_win_x64.exe"><img src="https://img.shields.io/badge/Download-EXE-blue?style=flat-square&logo=windows" alt="Windows x64"></a></td>
</tr>
<tr>
<td><b>Linux</b></td>
<td>x64 (AppImage)</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/Devsy_linux_x86_64.AppImage"><img src="https://img.shields.io/badge/Download-AppImage-blue?style=flat-square&logo=linux" alt="Linux AppImage"></a></td>
</tr>
<tr>
<td><b>Linux</b></td>
<td>x64 (Debian/Ubuntu)</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/Devsy_linux_amd64.deb"><img src="https://img.shields.io/badge/Download-DEB-blue?style=flat-square&logo=debian" alt="Linux DEB"></a></td>
</tr>
<tr>
<td><b>Linux</b></td>
<td>x64 (RPM)</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/Devsy_linux_x86_64.rpm"><img src="https://img.shields.io/badge/Download-RPM-blue?style=flat-square&logo=redhat" alt="Linux RPM"></a></td>
</tr>
<tr>
<td><b>Linux</b></td>
<td>x64 (Flatpak)</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/Devsy.flatpak"><img src="https://img.shields.io/badge/Download-Flatpak-blue?style=flat-square&logo=flatpak" alt="Linux Flatpak"></a></td>
</tr>
</table>

</td>
<td width="50%" valign="top">

<h3>CLI</h3>

<table>
<tr>
<th>Platform</th>
<th>Architecture</th>
<th>Download</th>
</tr>
<tr>
<td><b>macOS</b></td>
<td>Apple Silicon (ARM64)</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/devsy-darwin-arm64"><img src="https://img.shields.io/badge/Download-Binary-green?style=flat-square&logo=apple" alt="macOS ARM64 CLI"></a></td>
</tr>
<tr>
<td><b>macOS</b></td>
<td>Intel (x64)</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/devsy-darwin-amd64"><img src="https://img.shields.io/badge/Download-Binary-green?style=flat-square&logo=apple" alt="macOS x64 CLI"></a></td>
</tr>
<tr>
<td><b>Linux</b></td>
<td>x64</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/devsy-linux-amd64"><img src="https://img.shields.io/badge/Download-Binary-green?style=flat-square&logo=linux" alt="Linux x64 CLI"></a></td>
</tr>
<tr>
<td><b>Linux</b></td>
<td>ARM64</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/devsy-linux-arm64"><img src="https://img.shields.io/badge/Download-Binary-green?style=flat-square&logo=linux" alt="Linux ARM64 CLI"></a></td>
</tr>
<tr>
<td><b>Windows</b></td>
<td>x64</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/devsy-windows-amd64.exe"><img src="https://img.shields.io/badge/Download-EXE-green?style=flat-square&logo=windows" alt="Windows x64 CLI"></a></td>
</tr>
<tr>
<td><b>Windows</b></td>
<td>ARM64</td>
<td><a href="https://github.com/devsy-org/devsy/releases/latest/download/devsy-windows-arm64.exe"><img src="https://img.shields.io/badge/Download-EXE-green?style=flat-square&logo=windows" alt="Windows ARM64 CLI"></a></td>
</tr>
</table>

</td>
</tr>
</table>

<h2 align="center">Features</h2>
<p>
Devsy uses the open <a href="https://containers.dev/">DevContainer standard</a>. Workspaces are portable across provider backends.
</p>

<table>
<tr>
<td width="50%" valign="top">
<b>Cost savings</b><br>
Run workspaces locally or remotely. Auto-shutdown stops idle ones.
</td>
<td width="50%" valign="top">
<b>No vendor lock-in</b><br>
Use cloud providers or self-managed platforms.
</td>
</tr>
<tr>
<td width="50%" valign="top">
<b>Flexible development</b><br>
Run the same environment locally and remotely.
</td>
<td width="50%" valign="top">
<b>Cross-IDE support</b><br>
Works with VS Code and JetBrains.
</td>
</tr>
<tr>
<td width="50%" valign="top">
<b>Feature set</b><br>
Prebuilds, inactivity shutdown, and Git and Docker credential sync.
</td>
<td width="50%" valign="top">
<b>Desktop App</b><br>
The desktop app manages workspaces. The CLI runs automation and platform integration.
</td>
</tr>
</table>

<h2 align="center">Containers for agents</h2>
<p align="center">
Devsy runs each AI coding agent in its own container, built from the same <code>devcontainer.json</code> your team uses. What a container can reach depends on the provider, mounts, network, and configuration.
</p>

<table>
<tr>
<td width="50%" valign="top">
<b>Separate containers</b><br>
Each agent workspace runs in its own container, apart from your other workspaces.
</td>
<td width="50%" valign="top">
<b>Credential sync</b><br>
Git and Docker credentials sync into the workspace, and code in the container can use them. Review <code>devcontainer.json</code> before you start a workspace. See <a href="https://devsy.sh/docs/developing-in-workspaces/credentials">Reuse local credentials</a>.
</td>
</tr>
<tr>
<td width="50%" valign="top">
<b>Destroy and rebuild</b><br>
Delete a container and rebuild it from <code>devcontainer.json</code>.
</td>
<td width="50%" valign="top">
<b>One environment, many agents</b><br>
Start as many agent workspaces as you need from the definition your team uses for development.
</td>
</tr>
<tr>
<td width="50%" valign="top">
<b>Choose where agents run</b><br>
Use local Docker for small tasks. Use Kubernetes or cloud providers for many agents at once. Auto-shutdown stops idle agent workspaces.
</td>
<td width="50%" valign="top">
<b>Same setup every time</b><br>
Every workspace starts from the same definition.
</td>
</tr>
</table>
