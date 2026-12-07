import Foundation
import WebKit
import XCTest

/// Tests for iOS interactive HTML and SVG preview routing, URL encoding,
/// navigation security, and on-demand remote sub-resource loading
/// (docs/IOS-025-html-svg-preview.md).
nonisolated final class WebPreviewTests: XCTestCase {
    // MARK: - Extension routing

    func testShouldUseWebPreview() {
        for name in ["index.html", "REPORT.HTML", "page.htm", "diagram.svg", "Chart.SVG"] {
            let url = URL(fileURLWithPath: "/tmp/\(name)")
            XCTAssertTrue(WebPreviewSupport.shouldUseWebPreview(for: url), name)
            XCTAssertTrue(WebPreviewSupport.shouldUseWebPreview(forPath: "/tmp/\(name)"), name)
        }
        for name in ["shot.png", "photo.jpg", "doc.pdf", "notes.md", "code.swift", "Makefile"] {
            let url = URL(fileURLWithPath: "/tmp/\(name)")
            XCTAssertFalse(WebPreviewSupport.shouldUseWebPreview(for: url), name)
            XCTAssertFalse(WebPreviewSupport.shouldUseWebPreview(forPath: "/tmp/\(name)"), name)
        }
    }

    // MARK: - Root URL and relative asset resolution

    func testAbsolutePathRoundTripAndRelativeResolution() throws {
        let root = try XCTUnwrap(WebPreviewSupport.rootURL(for: "/tmp/report/index.html"))
        XCTAssertEqual(root.absoluteString, "windrex-preview://abs/tmp/report/index.html")
        XCTAssertEqual(WebPreviewSupport.remotePath(from: root), "/tmp/report/index.html")

        // Relative sibling image
        let img = try XCTUnwrap(URL(string: "assets/chart.png", relativeTo: root)?.absoluteURL)
        XCTAssertEqual(WebPreviewSupport.remotePath(from: img), "/tmp/report/assets/chart.png")

        // Parent directory stylesheet
        let css = try XCTUnwrap(URL(string: "../shared/style.css", relativeTo: root)?.absoluteURL)
        XCTAssertEqual(WebPreviewSupport.remotePath(from: css), "/tmp/shared/style.css")

        // Root-relative path stays absolute on remote host
        let other = try XCTUnwrap(URL(string: "/var/data/logo.svg", relativeTo: root)?.absoluteURL)
        XCTAssertEqual(WebPreviewSupport.remotePath(from: other), "/var/data/logo.svg")
    }

    func testRelativePathRoundTripAndContainment() throws {
        let root = try XCTUnwrap(WebPreviewSupport.rootURL(for: "./reports/q4/index.html"))
        XCTAssertEqual(root.absoluteString, "windrex-preview://rel/reports/q4/index.html")
        XCTAssertEqual(WebPreviewSupport.remotePath(from: root), "reports/q4/index.html")

        let img = try XCTUnwrap(URL(string: "./chart.png", relativeTo: root)?.absoluteURL)
        XCTAssertEqual(WebPreviewSupport.remotePath(from: img), "reports/q4/chart.png")

        let parent = try XCTUnwrap(URL(string: "../common.css", relativeTo: root)?.absoluteURL)
        XCTAssertEqual(WebPreviewSupport.remotePath(from: parent), "reports/common.css")

        // Excess `..` clamps at RFC 3986 root and never yields a `..` escape prefix.
        let clamped = try XCTUnwrap(URL(string: "../../../../etc/passwd", relativeTo: root)?.absoluteURL)
        let resolved = WebPreviewSupport.remotePath(from: clamped)
        XCTAssertEqual(resolved, "etc/passwd")
        XCTAssertFalse(resolved?.hasPrefix("..") ?? true)
    }

    func testParentRelativePathPreservesUpCount() throws {
        let root = try XCTUnwrap(WebPreviewSupport.rootURL(for: "../reports/index.html"))
        XCTAssertEqual(root.absoluteString, "windrex-preview://rel-up-1/reports/index.html")
        XCTAssertEqual(WebPreviewSupport.remotePath(from: root), "../reports/index.html")

        let sibling = try XCTUnwrap(URL(string: "plot.svg", relativeTo: root)?.absoluteURL)
        XCTAssertEqual(WebPreviewSupport.remotePath(from: sibling), "../reports/plot.svg")
    }

    func testHomeAndWindowsPaths() throws {
        let home = try XCTUnwrap(WebPreviewSupport.rootURL(for: "~/docs/report.html"))
        XCTAssertEqual(home.absoluteString, "windrex-preview://home/docs/report.html")
        XCTAssertEqual(WebPreviewSupport.remotePath(from: home), "~/docs/report.html")

        let homeAsset = try XCTUnwrap(URL(string: "fig.png", relativeTo: home)?.absoluteURL)
        XCTAssertEqual(WebPreviewSupport.remotePath(from: homeAsset), "~/docs/fig.png")

        let win = try XCTUnwrap(WebPreviewSupport.rootURL(for: "C:/work/report/index.html"))
        XCTAssertEqual(win.absoluteString, "windrex-preview://win/C:/work/report/index.html")
        XCTAssertEqual(WebPreviewSupport.remotePath(from: win), "C:/work/report/index.html")

        let winAsset = try XCTUnwrap(URL(string: "../a.js", relativeTo: win)?.absoluteURL)
        XCTAssertEqual(WebPreviewSupport.remotePath(from: winAsset), "C:/work/a.js")
    }

    func testSpacesAndUnicodePaths() throws {
        let root = try XCTUnwrap(WebPreviewSupport.rootURL(for: "/tmp/报告 2026/图表 #1.html"))
        XCTAssertEqual(WebPreviewSupport.remotePath(from: root), "/tmp/报告 2026/图表 #1.html")
    }

    func testUnsafePathsRejected() {
        for bad in ["", "/", "//server/share/a.html", "/??/C:/a.html", "C:\\dir\\a.html", "/tmp/a\0b.html", "~/../secret.html"] {
            XCTAssertNil(WebPreviewSupport.rootURL(for: bad), bad)
        }
        for badURL in [
            "https://example.com/a.html",
            "file:///etc/passwd",
            "windrex-preview://unknown/tmp/a.html",
            "windrex-preview://abs/",
            "windrex-preview://rel-up-999/a.html",
            "windrex-preview://abs//server/share/a.png",
        ] {
            XCTAssertNil(WebPreviewSupport.remotePath(from: URL(string: badURL)!), badURL)
        }
    }

    // MARK: - Content types

    func testContentTypes() {
        XCTAssertEqual(WebPreviewSupport.contentType(for: "index.html"), "text/html; charset=utf-8")
        XCTAssertEqual(WebPreviewSupport.contentType(for: "plot.SVG"), "image/svg+xml; charset=utf-8")
        XCTAssertEqual(WebPreviewSupport.contentType(for: "app.mjs"), "application/javascript; charset=utf-8")
        XCTAssertEqual(WebPreviewSupport.contentType(for: "style.css"), "text/css; charset=utf-8")
        XCTAssertEqual(WebPreviewSupport.contentType(for: "data.json"), "application/json; charset=utf-8")
        XCTAssertEqual(WebPreviewSupport.contentType(for: "chart.png"), "image/png")
        XCTAssertEqual(WebPreviewSupport.contentType(for: "font.woff2"), "font/woff2")
        XCTAssertEqual(WebPreviewSupport.contentType(for: "blob.unknownext999"), "application/octet-stream")
    }

    // MARK: - Navigation security policy

    func testNavigationPolicy() {
        let preview = URL(string: "windrex-preview://abs/tmp/report/page2.html")!
        XCTAssertEqual(WebPreviewSupport.navigationDecision(for: preview, navigationType: .linkActivated, isMainFrame: true), .allow)
        XCTAssertEqual(WebPreviewSupport.navigationDecision(for: preview, navigationType: .other, isMainFrame: true), .allow)

        let https = URL(string: "https://example.com/docs")!
        XCTAssertEqual(WebPreviewSupport.navigationDecision(for: https, navigationType: .linkActivated, isMainFrame: true), .openExternally(https))
        XCTAssertEqual(WebPreviewSupport.navigationDecision(for: https, navigationType: .other, isMainFrame: true), .cancel)
        XCTAssertEqual(WebPreviewSupport.navigationDecision(for: https, navigationType: .other, isMainFrame: false), .allow)

        let mail = URL(string: "mailto:demo@example.com")!
        XCTAssertEqual(WebPreviewSupport.navigationDecision(for: mail, navigationType: .linkActivated, isMainFrame: true), .openExternally(mail))
        XCTAssertEqual(WebPreviewSupport.navigationDecision(for: mail, navigationType: .other, isMainFrame: false), .cancel)

        let local = URL(string: "file:///etc/passwd")!
        XCTAssertEqual(WebPreviewSupport.navigationDecision(for: local, navigationType: .linkActivated, isMainFrame: true), .cancel)

        let tel = URL(string: "tel:123456")!
        XCTAssertEqual(WebPreviewSupport.navigationDecision(for: tel, navigationType: .linkActivated, isMainFrame: true), .cancel)

        let blank = URL(string: "about:blank")!
        XCTAssertEqual(WebPreviewSupport.navigationDecision(for: blank, navigationType: .other, isMainFrame: false), .allow)

        XCTAssertEqual(WebPreviewSupport.popupURL(for: https), https)
        XCTAssertNil(WebPreviewSupport.popupURL(for: local))
        XCTAssertNil(WebPreviewSupport.popupURL(for: tel))
    }

    // MARK: - RemotePreviewSchemeHandler

    @MainActor
    func testSchemeHandlerServesRootFromMemoryAndFetchesRelativeAssets() async throws {
        let rootURL = try XCTUnwrap(WebPreviewSupport.rootURL(for: "/tmp/report/index.html"))
        let htmlBytes = Data("<html><body><img src='chart.png'></body></html>".utf8)
        let pngBytes = Data([0x89, 0x50, 0x4E, 0x47])
        var fetchedPaths: [String] = []

        let handler = RemotePreviewSchemeHandler(
            rootURL: rootURL,
            rootPath: "/tmp/report/index.html",
            rootData: htmlBytes
        ) { path, _ in
            fetchedPaths.append(path)
            if path == "/tmp/report/chart.png" { return pngBytes }
            throw RexError(code: "no_file", message: "missing")
        }

        // 1. Root HTML served directly from memory without calling fetcher.
        let rootTask = MockSchemeTask(url: rootURL)
        handler.start(rootTask)
        XCTAssertTrue(fetchedPaths.isEmpty)
        XCTAssertEqual((rootTask.response as? HTTPURLResponse)?.statusCode, 200)
        XCTAssertEqual((rootTask.response as? HTTPURLResponse)?.value(forHTTPHeaderField: "Content-Type"), "text/html; charset=utf-8")
        XCTAssertEqual(rootTask.receivedData, htmlBytes)
        XCTAssertTrue(rootTask.finished)

        // 2. Relative PNG fetched on demand.
        let imgURL = try XCTUnwrap(URL(string: "chart.png", relativeTo: rootURL)?.absoluteURL)
        let imgTask = MockSchemeTask(url: imgURL)
        handler.start(imgTask)
        try await imgTask.waitUntilFinished()
        XCTAssertEqual(fetchedPaths, ["/tmp/report/chart.png"])
        XCTAssertEqual((imgTask.response as? HTTPURLResponse)?.statusCode, 200)
        XCTAssertEqual((imgTask.response as? HTTPURLResponse)?.value(forHTTPHeaderField: "Content-Type"), "image/png")
        XCTAssertEqual(imgTask.receivedData, pngBytes)

        // 3. Missing asset returns HTTP 404 cleanly.
        let missingURL = try XCTUnwrap(URL(string: "missing.css", relativeTo: rootURL)?.absoluteURL)
        let missingTask = MockSchemeTask(url: missingURL)
        handler.start(missingTask)
        try await missingTask.waitUntilFinished()
        XCTAssertEqual((missingTask.response as? HTTPURLResponse)?.statusCode, 404)
    }

    @MainActor
    func testSchemeHandlerEnforcesBudgetAndStopSafety() async throws {
        let rootURL = try XCTUnwrap(WebPreviewSupport.rootURL(for: "/tmp/report/index.html"))
        let handler = RemotePreviewSchemeHandler(
            rootURL: rootURL,
            rootPath: "/tmp/report/index.html",
            rootData: Data("<html></html>".utf8),
            maxAssetBytes: 10,
            maxSessionBytes: 12
        ) { path, _ in
            if path.hasSuffix("slow.js") {
                try await Task.sleep(for: .milliseconds(80))
                return Data("ok".utf8)
            }
            return Data(repeating: 0x41, count: 8)
        }

        // First 8-byte asset fits within 12-byte budget.
        let aURL = try XCTUnwrap(URL(string: "a.bin", relativeTo: rootURL)?.absoluteURL)
        let aTask = MockSchemeTask(url: aURL)
        handler.start(aTask)
        try await aTask.waitUntilFinished()
        XCTAssertEqual((aTask.response as? HTTPURLResponse)?.statusCode, 200)

        // Second 8-byte asset exceeds remaining 4-byte budget -> 413.
        let bURL = try XCTUnwrap(URL(string: "b.bin", relativeTo: rootURL)?.absoluteURL)
        let bTask = MockSchemeTask(url: bURL)
        handler.start(bTask)
        try await bTask.waitUntilFinished()
        XCTAssertEqual((bTask.response as? HTTPURLResponse)?.statusCode, 413)

        // Stopping an in-flight task prevents late delivery.
        let slowURL = try XCTUnwrap(URL(string: "slow.js", relativeTo: rootURL)?.absoluteURL)
        let slowTask = MockSchemeTask(url: slowURL)
        handler.start(slowTask)
        handler.stop(id: ObjectIdentifier(slowTask))
        try await Task.sleep(for: .milliseconds(120))
        XCTAssertFalse(slowTask.finished)
        XCTAssertNil(slowTask.response)
    }

    @MainActor
    func testWebPreviewControllerExecutesJSAndLoadsRelativeRemoteAsset() async throws {
        let dir = FileManager.default.temporaryDirectory.appending(path: "WebPreviewTest-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let fileURL = dir.appending(path: "benchmark-report.html")
        let html = """
        <!doctype html>
        <html lang="en">
        <head>
          <meta charset="utf-8">
          <meta name="viewport" content="width=device-width, initial-scale=1">
          <title>Benchmark Report</title>
          <style>
            body { font-family: -apple-system, sans-serif; margin: 20px; background: #f8fafc; color: #0f172a; }
            .card { background: #ffffff; border-radius: 14px; padding: 18px; box-shadow: 0 2px 10px rgba(15,23,42,0.08); margin-bottom: 16px; }
            .badge { display: inline-block; padding: 4px 10px; border-radius: 999px; background: #dcfce7; color: #166534; font-weight: 600; font-size: 13px; }
            h1 { margin: 8px 0 4px; font-size: 22px; }
            p { color: #475569; margin: 0 0 12px; }
            img { width: 100%; border-radius: 10px; border: 1px solid #e2e8f0; display: block; }
          </style>
        </head>
        <body>
          <div class="card">
            <span id="js-badge" class="badge">Loading…</span>
            <h1>Latency Report</h1>
            <p>Interactive HTML + relative remote SVG asset loaded via windrex-preview://</p>
            <img id="chart-img" src="./latency-chart.svg" alt="Latency Chart">
          </div>
          <script>
            document.getElementById('js-badge').textContent = 'JS Active · 46ms RTT';
          </script>
        </body>
        </html>
        """
        let htmlData = Data(html.utf8)
        try htmlData.write(to: fileURL)

        let svg = """
        <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 360 180">
          <rect width="360" height="180" rx="12" fill="#0f172a"/>
          <text x="20" y="34" fill="#e2e8f0" font-family="-apple-system, sans-serif" font-size="14" font-weight="600">Relative Asset: latency-chart.svg</text>
          <rect x="24" y="60" width="290" height="24" rx="6" fill="#334155"/>
          <rect x="24" y="60" width="260" height="24" rx="6" fill="#f97316"/>
          <text x="32" y="77" fill="#ffffff" font-family="monospace" font-size="12">Before: 420ms</text>
          <rect x="24" y="102" width="290" height="24" rx="6" fill="#334155"/>
          <rect x="24" y="102" width="44" height="24" rx="6" fill="#22c55e"/>
          <text x="76" y="119" fill="#86efac" font-family="monospace" font-size="12">After: 46ms</text>
        </svg>
        """
        let svgData = Data(svg.utf8)
        var fetched: [String] = []
        var closedCalled = false

        let rootURL = try XCTUnwrap(WebPreviewSupport.rootURL(for: "/tmp/reports/benchmark-report.html"))
        let vc = WebPreviewController(
            fileURL: fileURL,
            remotePath: "/tmp/reports/benchmark-report.html",
            rootURL: rootURL,
            initialData: htmlData,
            assetFetcher: { path, _ in
                fetched.append(path)
                if path == "/tmp/reports/latency-chart.svg" { return svgData }
                throw RexError(code: "no_file", message: "missing")
            },
            refreshRoot: { htmlData },
            closed: { closedCalled = true }
        )

        let nav = UINavigationController(rootViewController: vc)
        let window = UIWindow(frame: CGRect(x: 0, y: 0, width: 393, height: 852))
        window.rootViewController = nav
        window.makeKeyAndVisible()
        nav.view.layoutIfNeeded()

        // Wait for WKWebView to finish executing JS, loading the relative SVG, and updating title.
        let webView = try XCTUnwrap(vc.view.subviews.compactMap { $0 as? WKWebView }.first)
        var badgeText = ""
        var imgLoaded = false
        for _ in 0..<50 {
            if let res = try? await webView.evaluateJavaScript("[document.getElementById('js-badge')?.textContent || '', Boolean(document.getElementById('chart-img')?.complete && document.getElementById('chart-img')?.naturalWidth > 0)]") as? [Any],
               res.count == 2 {
                badgeText = res[0] as? String ?? ""
                imgLoaded = res[1] as? Bool ?? false
                if badgeText == "JS Active · 46ms RTT" && imgLoaded && vc.title == "Benchmark Report" { break }
            }
            try await Task.sleep(for: .milliseconds(100))
        }

        XCTAssertEqual(badgeText, "JS Active · 46ms RTT")
        XCTAssertTrue(imgLoaded, "relative SVG image should load through RemotePreviewSchemeHandler")
        XCTAssertEqual(fetched, ["/tmp/reports/latency-chart.svg"])
        XCTAssertEqual(vc.title, "Benchmark Report")

        if let shotPath = ProcessInfo.processInfo.environment["WINDREX_WEB_PREVIEW_SHOT"], !shotPath.isEmpty {
            let snap = try await webView.takeSnapshot(configuration: nil)
            let full = UIGraphicsImageRenderer(size: nav.view.bounds.size).image { ctx in
                UIColor.systemBackground.setFill()
                ctx.fill(nav.view.bounds)
                nav.view.layer.render(in: ctx.cgContext)
                let frameInNav = webView.convert(webView.bounds, to: nav.view)
                snap.draw(in: frameInNav)
            }
            try full.pngData()?.write(to: URL(fileURLWithPath: shotPath))
        }

        vc.presentationControllerDidDismiss(nav.presentationController!)
        XCTAssertTrue(closedCalled)
        XCTAssertFalse(FileManager.default.fileExists(atPath: dir.path))
    }
}

private final class MockSchemeTask: PreviewSchemeTask {
    let request: URLRequest
    var response: URLResponse?
    var receivedData = Data()
    var finished = false
    var failedError: (any Error)?
    private var continuation: CheckedContinuation<Void, Never>?

    init(url: URL) {
        self.request = URLRequest(url: url)
    }

    func didReceive(_ response: URLResponse) {
        self.response = response
    }

    func didReceive(_ data: Data) {
        receivedData.append(data)
    }

    func didFinish() {
        finished = true
        continuation?.resume()
        continuation = nil
    }

    func didFailWithError(_ error: any Error) {
        failedError = error
        continuation?.resume()
        continuation = nil
    }

    func waitUntilFinished() async throws {
        if finished || failedError != nil { return }
        await withCheckedContinuation { cont in
            self.continuation = cont
        }
    }
}
