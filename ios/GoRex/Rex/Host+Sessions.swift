import Foundation

extension Host {
    // MARK: Demo Mode

    /// Fills the host as Demo Mode's: the session it shows, its windows
    /// and what runs in them, all on the phone.
    func becomeDemo() {
        sessions = Demo.sessions()
        blocks = Demo.blocks()
    }

    /// A command typed in a demo terminal changes what the list shows, as
    /// the server's events would: the program's tile, and whether it works
    /// or waits for the user.
    func demoCommand(_ text: String, block: String) {
        guard isDemo else { return }
        let b = self.block(block)
        let first = text.split(separator: " ", maxSplits: 1, omittingEmptySubsequences: true)
            .first.map { $0.lowercased() } ?? ""
        switch first {
        case "claude":
            b.title = "Claude Code"
            b.program = "claude"
            b.statuses = [.init(id: "claude", state: "working", app: "claude", title: "Claude Code",
                                msg: "Reading Tabs.swift", updated: .now)]
        case "swift":
            b.title = "Tests"
            b.program = "swift"
            b.statuses = [.init(id: "swift-test", state: "done", app: "swift", title: "Tests",
                                msg: "312 tests passed in 4.2s", updated: .now)]
        case "npm":
            b.title = "Dashboard"
            b.program = "node"
            b.statuses = [.init(id: "vite", state: "working", progress: 10, app: "node", title: "Dashboard",
                                msg: "Starting Vite", updated: .now)]
        case "y", "yes":
            // The demo's question answered: nothing waits for the user now.
            let rest = (b.statuses ?? []).filter { $0.state != "blocked" }
            b.statuses = rest.isEmpty ? nil : rest
        default:
            break
        }
    }

    private static func demoID(_ prefix: String) -> String {
        prefix + "-" + UUID().uuidString.prefix(8).lowercased()
    }

    /// The blocks a session's windows hold.
    private static func demoBlocks(_ s: Session) -> [String] {
        (s.view?.windows ?? []).flatMap { w in
            [w.focused_block_id].compactMap { $0 } + (w.layers ?? []).flatMap { ($0.blocks ?? []).map(\.block_id) }
        }
    }

    /// Splits a demo window's pane, a new shell to its right, as the server
    /// would: the pane's place halves, the new block after it.
    private func demoAddSplit(beside anchor: String, in session: String) -> String? {
        guard let i = sessions.firstIndex(where: { $0.id == session }),
              var view = sessions[i].view, var windows = view.windows,
              let w = windows.firstIndex(where: { $0.holds(anchor) }) else { return nil }
        let block = Self.demoID("b")
        var layer = windows[w].layers?.first ?? .init(blocks: [.init(block_id: anchor)])
        var tiled = layer.blocks ?? [.init(block_id: anchor)]
        let at = tiled.firstIndex { $0.block_id == anchor }.map { $0 + 1 } ?? tiled.count
        tiled.insert(.init(block_id: block), at: at)
        layer.blocks = tiled
        let root = layer.layout ?? PaneLayout(rect: [0, 0, 1, 1], block_id: anchor)
        func leaf(_ n: PaneLayout) -> PaneLayout? {
            if n.block_id == anchor { return n }
            guard let s = n.split else { return nil }
            return leaf(s.before) ?? leaf(s.after)
        }
        if let n = leaf(root), let r = n.rect, r.count == 4 {
            let half = r[2] / 2
            n.split = PaneSplit(direction: "horizontal", ratio: 0.5,
                                before: PaneLayout(rect: [r[0], r[1], half, r[3]], block_id: anchor),
                                after: PaneLayout(rect: [r[0] + half, r[1], half, r[3]], block_id: block))
            n.block_id = nil
        }
        layer.layout = root
        windows[w].layers = [layer] + (windows[w].layers ?? []).dropFirst()
        view.windows = windows
        view.revision += 1
        sessions[i].view = view
        let b = Block()
        b.title = "Shell"
        b.program = "zsh"
        blocks[block] = b
        return block
    }

    /// Adds a window to a demo session, as the server would.
    @discardableResult
    private func demoAddWindow(_ id: String, block: String, to i: Int, command: [String]? = nil) -> String {
        var view = sessions[i].view ?? SessionView(revision: 0, session_id: sessions[i].id)
        view.windows = (view.windows ?? []) + [
            SessionView.Window(window_id: id, focused_block_id: block,
                               layers: [.init(blocks: [.init(block_id: block)])]),
        ]
        view.revision += 1
        sessions[i].view = view
        let b = Block()
        if let first = command?.first, !first.isEmpty {
            let p = Program.of(first)
            b.title = p.name.isEmpty ? first : p.name
            b.program = first
        } else {
            b.title = "Shell"
            b.program = "zsh"
        }
        blocks[block] = b
        return block
    }

    /// Closes a pane of a window, as the server would: its neighbor takes
    /// its place in the layout, and the window's focus moves off it.
    private func demoClosePane(_ block: String, in session: String) {
        guard let i = sessions.firstIndex(where: { $0.id == session }),
              var view = sessions[i].view, var windows = view.windows,
              let w = windows.firstIndex(where: { $0.holds(block) }),
              var layer = windows[w].layers?.first, var tiled = layer.blocks,
              let at = tiled.firstIndex(where: { $0.block_id == block }), tiled.count > 1 else { return }
        tiled.remove(at: at)
        layer.blocks = tiled
        // The kept side fills the room both had, laid out again from it.
        func place(_ n: PaneLayout, _ r: [Double]) {
            n.rect = r
            guard let s = n.split else { return }
            if s.direction == "horizontal" {
                let a = r[2] * s.ratio
                place(s.before, [r[0], r[1], a, r[3]])
                place(s.after, [r[0] + a, r[1], r[2] - a, r[3]])
            } else {
                let a = r[3] * s.ratio
                place(s.before, [r[0], r[1], r[2], a])
                place(s.after, [r[0], r[1] + a, r[2], r[3] - a])
            }
        }
        func prune(_ n: PaneLayout) {
            guard let s = n.split else { return }
            for (gone, kept) in [(s.before, s.after), (s.after, s.before)] where gone.block_id == block {
                n.block_id = kept.block_id
                n.split = kept.split
                if let r = n.rect, r.count == 4 { place(n, r) }
                return
            }
            prune(s.before)
            prune(s.after)
        }
        if let root = layer.layout { prune(root) }
        windows[w].layers = [layer] + (windows[w].layers ?? []).dropFirst()
        if windows[w].focused_block_id == block { windows[w].focused_block_id = tiled[min(at, tiled.count - 1)].block_id }
        view.windows = windows
        view.revision += 1
        sessions[i].view = view
        blocks[block] = nil
    }

    // MARK: Sessions & Windows

    /// Opens a new window running the shell (or command when given), in cwd
    /// when given, and returns its block. Without a cwd, a session whose
    /// project's home is this host starts it in the folder, or fails with
    /// conflict (folder_missing) when the folder is gone.
    func newWindow(in session: String, cwd: String? = nil, command: [String]? = nil) async throws -> String? {
        if isDemo {
            guard let i = sessions.firstIndex(where: { $0.id == session }) else { return nil }
            let window = Self.demoID("w"), block = Self.demoID("b")
            return demoAddWindow(window, block: block, to: i, command: command)
        }
        let r = try await live().call("session.new_window", [
            "session_id": session, "focus": false, "layout": ["block": shell(cwd: cwd, command: command)],
        ]).payload
        return (r["block_ids"] as? [Any])?.first as? String
    }

    /// Splits a pane of a window where it is: a new shell to its right, as
    /// the desktop's Split Right, and returns its block. The shared layout's
    /// focus stays where it is.
    func newSplit(beside block: String, in session: String) async throws -> String? {
        if isDemo { return demoAddSplit(beside: block, in: session) }
        let r = try await live().call("session.new_split", [
            "session_id": session, "anchor_id": block, "direction": "horizontal", "side": "after",
            "focus": false, "layout": ["block": shell],
        ]).payload
        return (r["block_ids"] as? [Any])?.first as? String
    }

    /// Closes a pane and ends its program; the window's last pane stays.
    func closePane(_ block: String, in session: String) async throws {
        if isDemo { return demoClosePane(block, in: session) }
        try await live().call("block.close", ["session_id": session, "block_id": block, "keep_last": true])
    }

    /// Makes a session, named by `label` or by the server, with a window
    /// running the shell, and returns the session and the window's block.
    func newSession(label: String? = nil, cwd: String? = nil) async throws -> (String, String)? {
        let trimmed = label?.trimmingCharacters(in: .whitespaces)
        let customLabel = (trimmed?.isEmpty == false) ? trimmed : nil
        if isDemo {
            let id = Self.demoID("s"), window = Self.demoID("w"), block = Self.demoID("b")
            let label = customLabel ?? String(localized: "New Session")
            let view = SessionView(revision: 1, session_id: id, label: label, windows: [
                .init(window_id: window, focused_block_id: block, layers: [.init(blocks: [.init(block_id: block)])]),
            ])
            sessions.append(Session(id: id, label: label, view: view))
            let b = Block()
            b.title = "Shell"
            b.program = "zsh"
            blocks[block] = b
            return (id, block)
        }
        var args: [String: Any] = ["initial_windows": [["layout": ["block": shell(cwd: cwd)]]]]
        if let customLabel { args["label"] = customLabel }
        let r = try await live().call("session.create", args).payload
        guard let s = r["session_id"] as? String,
              let w = (r["initial_windows"] as? [[String: Any]])?.first,
              let b = (w["block_ids"] as? [Any])?.first as? String else { return nil }
        return (s, b)
    }

    /// The block a new window runs: the shell, or the command of the host,
    /// in cwd when given.
    private var shell: [String: Any] { shell(cwd: nil) }

    private func shell(cwd: String?, command: [String]? = nil) -> [String: Any] {
        var block: [String: Any] = ["flavor": "com.superlogical.terminal.shell"]
        var options: [String: Any] = [:]
        let argv = (command?.isEmpty == false ? command : nil) ?? HostConfig.argv(config.command ?? "")
        if !argv.isEmpty { options["command"] = argv }
        if let cwd, !cwd.isEmpty { options["cwd"] = cwd }
        if !options.isEmpty { block["options"] = options }
        return block
    }

    // MARK: Projects

    /// Whether the host keeps projects in spaces, gorex.projects at version
    /// 2 (docs/MOD-002-projects.md): the list shows its projects and its tabs with
    /// no project. A host of before shows its sessions as before. Demo
    /// Mode's keeps them on the phone.
    var hasProjects: Bool {
        isDemo || (control?.featureVersions[Self.projectsFeature] ?? 0) >= 2
    }

    /// Whether the host lists its folders (gorex.dir.list), for a project's
    /// folder to be chosen there.
    var listsFolders: Bool {
        isDemo || (status == .online && control?.features.contains(Self.dirListFeature) ?? false)
    }

    /// A directory's folders, as gorex.dir.list answers.
    struct Folders: Equatable {
        var path: String
        var parent: String
        var home: String
        var dirs: [String]
        var more = false
        /// "not_found" or "denied", with path, parent and home still set.
        var code: String?

        init(path: String, parent: String, home: String, dirs: [String], more: Bool = false, code: String? = nil) {
            self.path = path
            self.parent = parent
            self.home = home
            self.dirs = dirs
            self.more = more
            self.code = code
        }

        init(_ p: [String: Any]) {
            path = p["path"] as? String ?? ""
            parent = p["parent"] as? String ?? ""
            home = p["home"] as? String ?? ""
            dirs = p["dirs"] as? [String] ?? []
            more = p["more"] as? Bool ?? false
            code = (p["code"] as? String).flatMap { $0.isEmpty ? nil : $0 }
        }

        /// A child's path: path and name joined with "/", which the server
        /// cleans; at Windows' drives each name is a path of its own.
        func child(_ name: String) -> String {
            if path.isEmpty || name.hasSuffix(":\\") || name.hasSuffix(":/") { return name }
            return path.hasSuffix("/") || path.hasSuffix("\\") ? path + name : path + "/" + name
        }
    }

    /// Lists the folders of path on the host: "" is the home directory.
    func folders(_ path: String, hidden: Bool = false) async throws -> Folders {
        if isDemo { return Demo.folders(path) }
        var p: [String: Any] = ["path": path]
        if hidden { p["hidden"] = true }
        return Folders(try await live().call("gorex.dir.list", p).payload)
    }

    /// What gorex.project.create did: made the project with its first tab,
    /// or found the folder a project of the host already.
    enum ProjectCreated: Equatable {
        case made(project: String, tab: String)
        case exists(project: String)
    }

    /// Makes a project of a folder on the host, in a space ("" is Default),
    /// with its first tab in the folder (gorex.project.create). A folder
    /// that is a project already gives that project.
    func createProject(name: String, dir: String, space: String) async throws -> ProjectCreated {
        if isDemo { return demoCreateProject(name: name, dir: dir, space: space) }
        do {
            let r = try await live().call("gorex.project.create", ["name": name, "dir": dir, "space": space]).payload
            guard let project = r["project_id"] as? String, !project.isEmpty else {
                throw RexError(code: "protocol", message: "gorex.project.create gave no project_id")
            }
            if r["code"] as? String == "exists" { return .exists(project: project) }
            guard let tab = r["tab_id"] as? String else {
                throw RexError(code: "protocol", message: "gorex.project.create gave no tab_id")
            }
            return .made(project: project, tab: tab)
        } catch let e as RexError where e.code == "exists" {
            // Told as an error, which names the project, else the project
            // is the one of the folder as the host lists it.
            if let id = e.projectID, !id.isEmpty { return .exists(project: id) }
            guard let s = sessions.first(where: { $0.project?.dir == dir }) else { throw e }
            return .exists(project: s.id)
        }
    }

    /// Moves a tab, with its panes and their programs, to another project
    /// of the host, or with "" to its tabs with no project
    /// (gorex.project.move).
    func moveTab(_ tab: String, to project: String) async throws {
        if isDemo { return demoMoveTab(tab, to: project) }
        try await live().call("gorex.project.move", ["tab_id": tab, "project_id": project])
    }

    /// Changes a project's name, color, space or pinned launchers; nil leaves
    /// a field as it is (gorex.project.update). The color "default" gives the
    /// default one back: the server takes "" as no change. For launchers,
    /// `.some(nil)` resets to all detected CLIs, `.some(ids)` pins those IDs.
    func updateProject(_ project: String, name: String? = nil, color: String? = nil, space: String? = nil, launchers: [String]?? = nil) async throws {
        if isDemo { return demoUpdateProject(project, name: name, color: color, space: space, launchers: launchers) }
        var p: [String: Any] = ["project_id": project]
        p["name"] = name
        p["color"] = color
        p["space"] = space
        if let launchers {
            p["launchers"] = launchers ?? NSNull()
        }
        try await live().call("gorex.project.update", p)
    }

    /// Renames a space on every project of the host (gorex.space.rename).
    func renameSpace(from: String, to: String) async throws {
        if isDemo {
            for i in sessions.indices where sessions[i].project?.space == from { sessions[i].project?.space = to }
            return
        }
        try await live().call("gorex.space.rename", ["from": from, "to": to])
        listSpaces()
    }

    /// Deletes a space on the host: its projects move to Default and no
    /// tab closes (gorex.space.delete). A server of before it (v0.41.0)
    /// does not know the method; a rename to Default does the same there.
    /// Gives the number of projects moved.
    @discardableResult
    func deleteSpace(_ name: String) async throws -> Int {
        if isDemo {
            let moved = sessions.indices.filter { sessions[$0].project?.space == name }
            for i in moved { sessions[i].project?.space = "" }
            return moved.count
        }
        let c = try live()
        let r: [String: Any]
        do {
            r = try await c.call("gorex.space.delete", ["name": name]).payload
        } catch let e as RexError where e.code == "method_not_found" {
            r = try await c.call("gorex.space.rename", ["from": name, "to": ""]).payload
        }
        listSpaces()
        return r["projects"] as? Int ?? 0
    }

    /// The block a tab's row opens, as the host shows it, else as the
    /// project's view reads it now, as for the tab a call just made.
    func block(ofTab tab: String, in project: String) async throws -> String? {
        if let w = sessions.first(where: { $0.id == project })?.view?.windows?.first(where: { $0.window_id == tab }) {
            return w.block
        }
        if isDemo { return nil }
        let v = try SessionView(response: try await live().call("session.view", ["session_id": project]).raw)
        setView(v)
        return v.windows?.first { $0.window_id == tab }?.block
    }

    /// Opens a tab with no project, in the host's home directory, and
    /// returns its session and block: in the session of the host's tabs
    /// with no project. A host that has none yet, as a fresh one, makes it
    /// with session.create, with the tab in it; the server lets the first
    /// one be made (docs/MOD-002-projects.md, Phases).
    func newLooseTab() async throws -> (String, String)? {
        if let s = sessions.first(where: { $0.project == nil }) {
            return try await newWindow(in: s.id).map { (s.id, $0) }
        }
        return try await newSession()
    }

    private func demoCreateProject(name: String, dir: String, space: String) -> ProjectCreated {
        if let s = sessions.first(where: { $0.project?.dir == dir }) { return .exists(project: s.id) }
        let id = Self.demoID("s"), window = Self.demoID("w"), block = Self.demoID("b")
        sessions.append(Session(id: id, label: name, view: SessionView(revision: 0, session_id: id, label: name),
                                project: .init(dir: dir, space: space, used: .now)))
        demoAddWindow(window, block: block, to: sessions.count - 1)
        return .made(project: id, tab: window)
    }

    private func demoMoveTab(_ tab: String, to project: String) {
        guard let from = sessions.firstIndex(where: { $0.view?.windows?.contains { $0.window_id == tab } == true }),
              var source = sessions[from].view, let j = source.windows?.firstIndex(where: { $0.window_id == tab }),
              let moved = source.windows?.remove(at: j) else { return }
        let to = project.isEmpty ? sessions.firstIndex { $0.project == nil } : sessions.firstIndex { $0.id == project }
        guard let to, to != from else { return }
        source.revision += 1
        sessions[from].view = source
        var target = sessions[to].view ?? SessionView(revision: 0, session_id: sessions[to].id)
        target.windows = (target.windows ?? []) + [moved]
        target.revision += 1
        sessions[to].view = target
    }

    private func demoUpdateProject(_ project: String, name: String?, color: String?, space: String?, launchers: [String]?? = nil) {
        guard let i = sessions.firstIndex(where: { $0.id == project }), sessions[i].project != nil else { return }
        if let name, !name.isEmpty { sessions[i].label = name }
        if let color, !color.isEmpty { sessions[i].project?.color = color == "default" ? nil : color }
        if let space { sessions[i].project?.space = space }
        if let launchers { sessions[i].project?.launchers = launchers }
    }

    /// Names a window; an empty name gives back its default.
    func renameWindow(_ window: String, in session: String, to label: String) async throws {
        if isDemo {
            guard let i = sessions.firstIndex(where: { $0.id == session }), var view = sessions[i].view,
                  var windows = view.windows, let j = windows.firstIndex(where: { $0.window_id == window })
            else { return }
            windows[j].label = label.isEmpty ? nil : label
            view.windows = windows
            view.revision += 1
            sessions[i].view = view
            return
        }
        try await live().call("session.set_window_label", ["session_id": session, "window_id": window, "label": label])
    }

    /// Moves a window before another, or to the end when before is nil.
    func moveWindow(_ window: String, in session: String, before: String?) async throws {
        if isDemo {
            guard let i = sessions.firstIndex(where: { $0.id == session }), var view = sessions[i].view,
                  var windows = view.windows, let from = windows.firstIndex(where: { $0.window_id == window })
            else { return }
            let moved = windows.remove(at: from)
            if let before, let to = windows.firstIndex(where: { $0.window_id == before }) {
                windows.insert(moved, at: to)
            } else {
                windows.append(moved)
            }
            view.windows = windows
            view.revision += 1
            sessions[i].view = view
            return
        }
        var p: [String: Any] = ["session_id": session, "window_id": window]
        if let before { p["before_window_id"] = before }
        try await live().call("session.move_window", p)
    }

    /// The window to move a window before, for it to take the place of
    /// another row shown: before that row when it is above, else just
    /// after it, before the next window in the server's order, nil at the
    /// end. The server's order also has windows the list leaves out.
    static func before(_ window: String, onto target: String, shown: [String], all: [String]) -> String? {
        guard let from = shown.firstIndex(of: window), let to = shown.firstIndex(of: target), to > from else { return target }
        let after = all.firstIndex(of: target).map { $0 + 1 } ?? all.count
        return after < all.count ? all[after] : nil
    }

    /// Names a session; an empty name gives back its default.
    func renameSession(_ session: String, to label: String) async throws {
        if isDemo {
            guard let i = sessions.firstIndex(where: { $0.id == session }) else { return }
            sessions[i].label = label
            if var view = sessions[i].view {
                view.label = label.isEmpty ? nil : label
                view.revision += 1
                sessions[i].view = view
            }
            return
        }
        try await live().call("session.set_label", ["session_id": session, "label": label])
    }

    /// Closes a session, its windows and their panes.
    func closeSession(_ session: String) async throws {
        if isDemo {
            guard let i = sessions.firstIndex(where: { $0.id == session }) else { return }
            let held = Self.demoBlocks(sessions[i])
            sessions.remove(at: i)
            for b in held { blocks[b] = nil }
            return
        }
        try await live().call("session.destroy", ["session_id": session])
    }

    /// Closes a window and its panes.
    func closeWindow(_ window: String, in session: String) async throws {
        if isDemo {
            guard let i = sessions.firstIndex(where: { $0.id == session }), var view = sessions[i].view,
                  var windows = view.windows, let j = windows.firstIndex(where: { $0.window_id == window })
            else { return }
            let closed = windows.remove(at: j)
            view.windows = windows
            view.revision += 1
            sessions[i].view = view
            for b in [closed.focused_block_id].compactMap({ $0 }) + (closed.layers ?? []).flatMap({ ($0.blocks ?? []).map(\.block_id) }) {
                blocks[b] = nil
            }
            return
        }
        try await live().call("session.close_window", ["session_id": session, "window_id": window])
    }
}
