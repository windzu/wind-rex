import QuickLook
import UIKit
import UniformTypeIdentifiers
import WebKit

/// Pure routing, URL-mapping, MIME, and navigation-policy logic for iOS HTML
/// and SVG preview (docs/IOS-025-html-svg-preview.md). Kept free of UIKit
/// presentation state so unit tests cover every edge case directly.
nonisolated enum WebPreviewSupport {
    static let scheme = "windrex-preview"

    /// File extensions opened in `WebPreviewController` instead of QuickLook.
    static let extensions: Set<String> = ["html", "htm", "svg"]

    /// Maximum size of a single on-demand remote sub-resource (20 MiB).
    static let maxAssetBytes = 20 << 20

    /// Maximum cumulative remote sub-resource bytes per preview session (64 MiB).
    static let maxSessionBytes = 64 << 20

    static func shouldUseWebPreview(for url: URL) -> Bool {
        extensions.contains(url.pathExtension.lowercased())
    }

    static func shouldUseWebPreview(forPath path: String) -> Bool {
        let ext = (path as NSString).pathExtension.lowercased()
        return extensions.contains(ext)
    }

    /// Maps a remote host path to a canonical `windrex-preview://` URL so WebKit
    /// resolves relative assets (`./chart.png`, `../shared/a.css`, sibling `.html`)
    /// using standard RFC 3986 rules without touching the local iOS filesystem.
    static func rootURL(for remotePath: String) -> URL? {
        guard !remotePath.isEmpty,
              !remotePath.contains("\0"),
              !remotePath.contains("\\"),
              !FileLink.remote(remotePath) else { return nil }

        let host: String
        let urlPath: String

        if remotePath.hasPrefix("~/") {
            let rest = FileLink.clean(String(remotePath.dropFirst(2)))
            guard !rest.isEmpty, rest != ".", !rest.hasPrefix("..") else { return nil }
            host = "home"
            urlPath = "/" + rest
        } else if isWindowsDrivePath(remotePath) {
            let cleaned = FileLink.clean(remotePath)
            guard isWindowsDrivePath(cleaned) else { return nil }
            host = "win"
            urlPath = "/" + cleaned
        } else if remotePath.hasPrefix("/") {
            let cleaned = FileLink.clean(remotePath)
            guard cleaned.hasPrefix("/"), cleaned != "/", !FileLink.remote(cleaned) else { return nil }
            host = "abs"
            urlPath = cleaned
        } else {
            let cleaned = FileLink.clean(remotePath)
            guard !cleaned.isEmpty, cleaned != "." else { return nil }
            var segs = cleaned.split(separator: "/", omittingEmptySubsequences: true)
            var upCount = 0
            while segs.first == ".." {
                segs.removeFirst()
                upCount += 1
            }
            guard !segs.isEmpty else { return nil }
            host = upCount == 0 ? "rel" : "rel-up-\(upCount)"
            urlPath = "/" + segs.joined(separator: "/")
        }

        var c = URLComponents()
        c.scheme = scheme
        c.host = host
        c.path = urlPath
        return c.url
    }

    /// Reverses a `windrex-preview://` URL (including WebKit-resolved relative
    /// sub-resource URLs) back to a safe remote host path for `Host.download`.
    static func remotePath(from previewURL: URL) -> String? {
        guard previewURL.scheme?.lowercased() == scheme,
              let host = previewURL.host(percentEncoded: false)?.lowercased() else { return nil }
        let rawPath = previewURL.path(percentEncoded: false)
        guard !rawPath.isEmpty,
              !rawPath.contains("\0"),
              !rawPath.contains("\\"),
              !FileLink.remote(rawPath) else { return nil }

        let candidate: String
        if host == "abs" {
            let cleaned = FileLink.clean(rawPath)
            guard cleaned.hasPrefix("/"), cleaned != "/", !FileLink.remote(cleaned) else { return nil }
            candidate = cleaned
        } else if host == "home" {
            let stripped = rawPath.hasPrefix("/") ? String(rawPath.dropFirst()) : rawPath
            let cleaned = FileLink.clean(stripped)
            guard !cleaned.isEmpty, cleaned != ".", !cleaned.hasPrefix("..") else { return nil }
            candidate = "~/" + cleaned
        } else if host == "win" {
            let stripped = rawPath.hasPrefix("/") ? String(rawPath.dropFirst()) : rawPath
            let cleaned = FileLink.clean(stripped)
            guard isWindowsDrivePath(cleaned) else { return nil }
            candidate = cleaned
        } else if host == "rel" {
            let stripped = rawPath.hasPrefix("/") ? String(rawPath.dropFirst()) : rawPath
            let cleaned = FileLink.clean(stripped)
            guard !cleaned.isEmpty, cleaned != ".", !cleaned.hasPrefix("..") else { return nil }
            candidate = cleaned
        } else if host.hasPrefix("rel-up-"), let upCount = Int(host.dropFirst("rel-up-".count)), upCount > 0, upCount <= 32 {
            let stripped = rawPath.hasPrefix("/") ? String(rawPath.dropFirst()) : rawPath
            let cleaned = FileLink.clean(stripped)
            guard !cleaned.isEmpty, cleaned != ".", !cleaned.hasPrefix("..") else { return nil }
            candidate = Array(repeating: "..", count: upCount).joined(separator: "/") + "/" + cleaned
        } else {
            return nil
        }

        guard !FileLink.remote(candidate) else { return nil }
        return candidate
    }

    /// MIME type + optional UTF-8 charset for HTTPURLResponse in the scheme handler.
    static func contentType(for path: String) -> String {
        let ext = (path as NSString).pathExtension.lowercased()
        switch ext {
        case "html", "htm": return "text/html; charset=utf-8"
        case "svg": return "image/svg+xml; charset=utf-8"
        case "css": return "text/css; charset=utf-8"
        case "js", "mjs", "cjs": return "application/javascript; charset=utf-8"
        case "json", "map": return "application/json; charset=utf-8"
        case "txt", "log", "csv", "md": return "text/plain; charset=utf-8"
        case "xml": return "application/xml; charset=utf-8"
        case "png": return "image/png"
        case "jpg", "jpeg": return "image/jpeg"
        case "gif": return "image/gif"
        case "webp": return "image/webp"
        case "avif": return "image/avif"
        case "ico": return "image/x-icon"
        case "bmp": return "image/bmp"
        case "heic": return "image/heic"
        case "woff": return "font/woff"
        case "woff2": return "font/woff2"
        case "ttf": return "font/ttf"
        case "otf": return "font/otf"
        case "pdf": return "application/pdf"
        case "mp4": return "video/mp4"
        case "webm": return "video/webm"
        case "mp3": return "audio/mpeg"
        case "wav": return "audio/wav"
        default:
            if !ext.isEmpty, let mime = UTType(filenameExtension: ext)?.preferredMIMEType {
                return mime
            }
            return "application/octet-stream"
        }
    }

    enum NavigationDecision: Equatable {
        case allow
        case openExternally(URL)
        case cancel
    }

    /// Strict navigation policy for WebPreviewController:
    /// - `windrex-preview://` stays inside the WebView (root document + sibling HTML links).
    /// - `about:blank`, `data:`, and `blob:` stay inside the WebView for inline frames/canvases.
    /// - User-tapped `http://`, `https://`, and `mailto:` links open externally in the system app.
    /// - Programmatic main-frame redirects to external sites, `file://`, and custom schemes are blocked.
    static func navigationDecision(for url: URL, navigationType: WKNavigationType, isMainFrame: Bool) -> NavigationDecision {
        let s = url.scheme?.lowercased() ?? ""
        if s == scheme {
            return .allow
        }
        if s == "about" {
            return url.absoluteString.lowercased() == "about:blank" ? .allow : .cancel
        }
        if s == "data" || s == "blob" {
            return isMainFrame && navigationType == .linkActivated ? .cancel : .allow
        }
        if ["http", "https", "mailto"].contains(s) {
            if isMainFrame {
                return navigationType == .linkActivated ? .openExternally(url) : .cancel
            }
            // Allow embedded HTTPS/HTTP iframes only if explicitly framed.
            return (s == "https" || s == "http") ? .allow : .cancel
        }
        return .cancel
    }

    /// Policy for `window.open` / `target="_blank"` requests.
    static func popupURL(for url: URL?) -> URL? {
        guard let url, let s = url.scheme?.lowercased(), ["http", "https", "mailto"].contains(s) else { return nil }
        return url
    }

    private static func isWindowsDrivePath(_ path: String) -> Bool {
        let chars = Array(path)
        return chars.count >= 3 && chars[0].isASCII && chars[0].isLetter && chars[1] == ":" && chars[2] == "/"
    }
}

/// Abstract response sink matching `WKURLSchemeTask` so `RemotePreviewSchemeHandler`
/// can be unit-tested without constructing a live `WKWebView` task.
protocol PreviewSchemeTask: AnyObject {
    var request: URLRequest { get }
    func didReceive(_ response: URLResponse)
    func didReceive(_ data: Data)
    func didFinish()
    func didFailWithError(_ error: any Error)
}

/// Concrete `WKURLSchemeHandler` serving the already-downloaded root HTML/SVG
/// from memory and streaming relative sub-resources on demand via `Host.download`.
final class RemotePreviewSchemeHandler: NSObject, WKURLSchemeHandler {
    typealias AssetFetcher = @MainActor (_ remotePath: String, _ maxBytes: Int) async throws -> Data

    private let rootURL: URL
    private let rootPath: String
    private var rootData: Data
    private let assetFetcher: AssetFetcher
    private let maxAssetBytes: Int
    private let maxSessionBytes: Int

    private var fetchedBytes = 0
    private var activeTasks: [ObjectIdentifier: Task<Void, Never>] = [:]

    init(rootURL: URL,
         rootPath: String,
         rootData: Data,
         maxAssetBytes: Int = WebPreviewSupport.maxAssetBytes,
         maxSessionBytes: Int = WebPreviewSupport.maxSessionBytes,
         assetFetcher: @escaping AssetFetcher) {
        self.rootURL = rootURL
        self.rootPath = rootPath
        self.rootData = rootData
        self.maxAssetBytes = maxAssetBytes
        self.maxSessionBytes = maxSessionBytes
        self.assetFetcher = assetFetcher
        super.init()
    }

    /// Replaces cached root bytes (e.g., on explicit Reload) and resets session budget.
    func updateRootData(_ data: Data) {
        rootData = data
        fetchedBytes = 0
    }

    func cancelAll() {
        for task in activeTasks.values { task.cancel() }
        activeTasks.removeAll()
    }

    func webView(_ webView: WKWebView, start urlSchemeTask: any WKURLSchemeTask) {
        startTask(urlSchemeTask)
    }

    func webView(_ webView: WKWebView, stop urlSchemeTask: any WKURLSchemeTask) {
        stopTask(urlSchemeTask)
    }

    func startTask(_ task: any WKURLSchemeTask) {
        let adapter = WKSchemeTaskAdapter(task)
        start(adapter, id: ObjectIdentifier(task))
    }

    func stopTask(_ task: any WKURLSchemeTask) {
        stop(id: ObjectIdentifier(task))
    }

    func start(_ task: any PreviewSchemeTask, id: ObjectIdentifier? = nil) {
        let taskID = id ?? ObjectIdentifier(task)
        guard let url = task.request.url else {
            finish(task, statusCode: 400, contentType: "text/plain; charset=utf-8", data: Data("Bad Request".utf8), url: rootURL)
            return
        }

        // Serve the pre-downloaded root file directly from memory when paths match.
        if normalizedMatch(url, rootURL) {
            finish(task, statusCode: 200, contentType: WebPreviewSupport.contentType(for: rootPath), data: rootData, url: url)
            return
        }

        guard let remotePath = WebPreviewSupport.remotePath(from: url) else {
            finish(task, statusCode: 403, contentType: "text/plain; charset=utf-8", data: Data("Forbidden".utf8), url: url)
            return
        }

        let remaining = maxSessionBytes - fetchedBytes
        guard remaining > 0 else {
            finish(task, statusCode: 413, contentType: "text/plain; charset=utf-8", data: Data("Preview asset budget exceeded".utf8), url: url)
            return
        }
        let cap = min(maxAssetBytes, remaining)

        let work = Task { [weak self] in
            guard let self else { return }
            defer { self.activeTasks.removeValue(forKey: taskID) }
            do {
                let data = try await self.assetFetcher(remotePath, cap)
                guard !Task.isCancelled, self.activeTasks[taskID] != nil else { return }
                guard data.count <= cap, self.fetchedBytes + data.count <= self.maxSessionBytes else {
                    self.finish(task, statusCode: 413, contentType: "text/plain; charset=utf-8", data: Data("Asset too large".utf8), url: url)
                    return
                }
                self.fetchedBytes += data.count
                self.finish(task, statusCode: 200, contentType: WebPreviewSupport.contentType(for: remotePath), data: data, url: url)
            } catch is CancellationError {
                return
            } catch let rex as RexError where rex.code == "no_file" {
                guard !Task.isCancelled, self.activeTasks[taskID] != nil else { return }
                self.finish(task, statusCode: 404, contentType: "text/plain; charset=utf-8", data: Data("Not Found".utf8), url: url)
            } catch let rex as RexError where rex.code == "too_large" {
                guard !Task.isCancelled, self.activeTasks[taskID] != nil else { return }
                self.finish(task, statusCode: 413, contentType: "text/plain; charset=utf-8", data: Data("Too Large".utf8), url: url)
            } catch {
                guard !Task.isCancelled, self.activeTasks[taskID] != nil else { return }
                self.finish(task, statusCode: 502, contentType: "text/plain; charset=utf-8", data: Data("Failed to load asset".utf8), url: url)
            }
        }
        activeTasks[taskID] = work
    }

    func stop(id: ObjectIdentifier) {
        activeTasks.removeValue(forKey: id)?.cancel()
    }

    private func normalizedMatch(_ lhs: URL, _ rhs: URL) -> Bool {
        lhs.scheme?.lowercased() == rhs.scheme?.lowercased()
            && lhs.host(percentEncoded: false)?.lowercased() == rhs.host(percentEncoded: false)?.lowercased()
            && lhs.path(percentEncoded: false) == rhs.path(percentEncoded: false)
    }

    private func finish(_ task: any PreviewSchemeTask, statusCode: Int, contentType: String, data: Data, url: URL) {
        let headers: [String: String] = [
            "Content-Type": contentType,
            "Content-Length": "\(data.count)",
            "Cache-Control": "no-store",
            "Access-Control-Allow-Origin": "*",
        ]
        let response = HTTPURLResponse(url: url, statusCode: statusCode, httpVersion: "HTTP/1.1", headerFields: headers)
            ?? URLResponse(url: url, mimeType: contentType, expectedContentLength: data.count, textEncodingName: nil)
        task.didReceive(response)
        task.didReceive(data)
        task.didFinish()
    }
}

private final class WKSchemeTaskAdapter: PreviewSchemeTask {
    private let base: any WKURLSchemeTask
    init(_ base: any WKURLSchemeTask) { self.base = base }
    var request: URLRequest { base.request }
    func didReceive(_ response: URLResponse) { base.didReceive(response) }
    func didReceive(_ data: Data) { base.didReceive(data) }
    func didFinish() { base.didFinish() }
    func didFailWithError(_ error: any Error) { base.didFailWithError(error) }
}

/// Interactive HTML and SVG viewer backed by an ephemeral `WKWebView` and
/// `RemotePreviewSchemeHandler` (docs/IOS-025-html-svg-preview.md).
final class WebPreviewController: UIViewController, WKNavigationDelegate, WKUIDelegate, UIAdaptivePresentationControllerDelegate {
    private let fileURL: URL
    private let remotePath: String
    private let rootURL: URL
    private let schemeHandler: RemotePreviewSchemeHandler
    private let refreshRoot: @MainActor () async throws -> Data
    private let closed: () -> Void

    private var webView: WKWebView!
    private let progressView = UIProgressView(progressViewStyle: .bar)
    private var progressObservation: NSKeyValueObservation?
    private var titleObservation: NSKeyValueObservation?
    private var backObservation: NSKeyValueObservation?
    private var forwardObservation: NSKeyValueObservation?
    private var backButton: UIBarButtonItem!
    private var forwardButton: UIBarButtonItem!
    private var reloadTask: Task<Void, Never>?
    private var cleanedUp = false

    /// Wraps `WebPreviewController` in a `UINavigationController` ready to present
    /// over the terminal.
    static func navigation(fileURL: URL,
                           remotePath: String,
                           host: Host,
                           block: String,
                           session: String,
                           maxRootBytes: Int = 256 << 20,
                           closed: @escaping () -> Void) -> UINavigationController? {
        guard let rootURL = WebPreviewSupport.rootURL(for: remotePath),
              let data = try? Data(contentsOf: fileURL) else { return nil }
        let fetcher: RemotePreviewSchemeHandler.AssetFetcher = { assetPath, cap in
            let r = try await host.download(assetPath, block: block, session: session, maxBytes: cap)
            guard let temp = r.file else {
                throw RexError(code: "protocol", message: "the download sent no file")
            }
            defer { try? FileManager.default.removeItem(at: temp) }
            return try await Task.detached { try Data(contentsOf: temp) }.value
        }
        let vc = WebPreviewController(
            fileURL: fileURL,
            remotePath: remotePath,
            rootURL: rootURL,
            initialData: data,
            assetFetcher: fetcher,
            refreshRoot: { try await fetcher(remotePath, maxRootBytes) },
            closed: closed
        )
        let nav = UINavigationController(rootViewController: vc)
        nav.modalPresentationStyle = .pageSheet
        nav.presentationController?.delegate = vc
        return nav
    }

    init(fileURL: URL,
         remotePath: String,
         rootURL: URL,
         initialData: Data,
         assetFetcher: @escaping RemotePreviewSchemeHandler.AssetFetcher,
         refreshRoot: @escaping @MainActor () async throws -> Data,
         closed: @escaping () -> Void) {
        self.fileURL = fileURL
        self.remotePath = remotePath
        self.rootURL = rootURL
        self.schemeHandler = RemotePreviewSchemeHandler(
            rootURL: rootURL,
            rootPath: remotePath,
            rootData: initialData,
            assetFetcher: assetFetcher
        )
        self.refreshRoot = refreshRoot
        self.closed = closed
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) { fatalError() }

    deinit {
        progressObservation?.invalidate()
        titleObservation?.invalidate()
        backObservation?.invalidate()
        forwardObservation?.invalidate()
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .systemBackground
        title = fileURL.lastPathComponent

        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        config.allowsInlineMediaPlayback = true
        config.defaultWebpagePreferences.allowsContentJavaScript = true
        config.setURLSchemeHandler(schemeHandler, forURLScheme: WebPreviewSupport.scheme)

        let wv = WKWebView(frame: .zero, configuration: config)
        wv.navigationDelegate = self
        wv.uiDelegate = self
        wv.allowsBackForwardNavigationGestures = true
        wv.translatesAutoresizingMaskIntoConstraints = false
        wv.backgroundColor = .systemBackground
        webView = wv

        progressView.translatesAutoresizingMaskIntoConstraints = false
        progressView.isHidden = true

        view.addSubview(wv)
        view.addSubview(progressView)
        NSLayoutConstraint.activate([
            progressView.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor),
            progressView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            progressView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            wv.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor),
            wv.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            wv.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            wv.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])

        configureNavigationItems()
        observeWebView()
        wv.load(URLRequest(url: rootURL))
    }

    private func configureNavigationItems() {
        let closeItem = UIBarButtonItem(
            image: UIImage(systemName: "xmark"),
            style: .plain,
            target: self,
            action: #selector(closeTapped)
        )
        closeItem.accessibilityLabel = String(localized: "Close")
        navigationItem.leftBarButtonItem = closeItem

        let shareItem = UIBarButtonItem(
            image: UIImage(systemName: "square.and.arrow.up"),
            style: .plain,
            target: self,
            action: #selector(shareTapped(_:))
        )
        shareItem.accessibilityLabel = String(localized: "Share")

        let moreMenu = UIMenu(children: [
            UIAction(title: String(localized: "Reload"), image: UIImage(systemName: "arrow.clockwise")) { [weak self] _ in
                self?.reloadTapped()
            },
            UIAction(title: String(localized: "Quick Look"), image: UIImage(systemName: "doc.text.magnifyingglass")) { [weak self] _ in
                self?.quickLookTapped()
            },
        ])
        let moreItem = UIBarButtonItem(
            image: UIImage(systemName: "ellipsis.circle"),
            menu: moreMenu
        )
        moreItem.accessibilityLabel = String(localized: "More")

        navigationItem.rightBarButtonItems = [moreItem, shareItem]

        backButton = UIBarButtonItem(
            image: UIImage(systemName: "chevron.backward"),
            style: .plain,
            target: self,
            action: #selector(goBackTapped)
        )
        backButton.isEnabled = false
        forwardButton = UIBarButtonItem(
            image: UIImage(systemName: "chevron.forward"),
            style: .plain,
            target: self,
            action: #selector(goForwardTapped)
        )
        forwardButton.isEnabled = false
        toolbarItems = [
            backButton,
            .fixedSpace(20),
            forwardButton,
            .flexibleSpace(),
        ]
    }

    private func observeWebView() {
        progressObservation = webView.observe(\.estimatedProgress, options: [.new]) { [weak self] wv, _ in
            Task { @MainActor [weak self] in
                guard let self else { return }
                let p = Float(wv.estimatedProgress)
                self.progressView.isHidden = p >= 1.0
                self.progressView.setProgress(p, animated: true)
            }
        }
        titleObservation = webView.observe(\.title, options: [.new]) { [weak self] wv, _ in
            Task { @MainActor [weak self] in
                guard let self else { return }
                if let t = wv.title, !t.isEmpty {
                    self.title = t
                }
            }
        }
        backObservation = webView.observe(\.canGoBack, options: [.new]) { [weak self] wv, _ in
            Task { @MainActor [weak self] in
                self?.updateHistoryToolbar(canGoBack: wv.canGoBack, canGoForward: wv.canGoForward)
            }
        }
        forwardObservation = webView.observe(\.canGoForward, options: [.new]) { [weak self] wv, _ in
            Task { @MainActor [weak self] in
                self?.updateHistoryToolbar(canGoBack: wv.canGoBack, canGoForward: wv.canGoForward)
            }
        }
    }

    private func updateHistoryToolbar(canGoBack: Bool, canGoForward: Bool) {
        backButton.isEnabled = canGoBack
        forwardButton.isEnabled = canGoForward
        let show = canGoBack || canGoForward
        navigationController?.setToolbarHidden(!show, animated: true)
    }

    @objc private func closeTapped() {
        dismiss(animated: true) { [weak self] in
            self?.finishSession()
        }
    }

    @objc private func goBackTapped() {
        webView.goBack()
    }

    @objc private func goForwardTapped() {
        webView.goForward()
    }

    @objc private func shareTapped(_ sender: UIBarButtonItem) {
        let activity = UIActivityViewController(activityItems: [fileURL], applicationActivities: nil)
        activity.popoverPresentationController?.barButtonItem = sender
        present(activity, animated: true)
    }

    private func reloadTapped() {
        reloadTask?.cancel()
        progressView.isHidden = false
        progressView.setProgress(0.15, animated: false)
        reloadTask = Task { [weak self] in
            guard let self else { return }
            if let fresh = try? await self.refreshRoot() {
                guard !Task.isCancelled else { return }
                self.schemeHandler.updateRootData(fresh)
                try? fresh.write(to: self.fileURL, options: .atomic)
            }
            guard !Task.isCancelled else { return }
            self.webView.reload()
        }
    }

    private func quickLookTapped() {
        let ql = RetainedQuickLookController(url: fileURL)
        present(ql, animated: true)
    }

    // MARK: - UIAdaptivePresentationControllerDelegate

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        if isBeingDismissed || (navigationController?.isBeingDismissed ?? false) {
            finishSession()
        }
    }

    func presentationControllerDidDismiss(_ presentationController: UIPresentationController) {
        finishSession()
    }

    // MARK: - WKNavigationDelegate

    func webView(_ webView: WKWebView,
                 decidePolicyFor navigationAction: WKNavigationAction,
                 decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
        guard let url = navigationAction.request.url else {
            decisionHandler(.cancel)
            return
        }
        let isMainFrame = navigationAction.targetFrame?.isMainFrame ?? true
        switch WebPreviewSupport.navigationDecision(for: url, navigationType: navigationAction.navigationType, isMainFrame: isMainFrame) {
        case .allow:
            decisionHandler(.allow)
        case .openExternally(let externalURL):
            UIApplication.shared.open(externalURL)
            decisionHandler(.cancel)
        case .cancel:
            decisionHandler(.cancel)
        }
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        progressView.isHidden = true
        if let currentTitle = webView.title, !currentTitle.isEmpty {
            title = currentTitle
        } else if let current = webView.url, let path = WebPreviewSupport.remotePath(from: current) {
            title = (path as NSString).lastPathComponent
        }
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: any Error) {
        progressView.isHidden = true
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: any Error) {
        progressView.isHidden = true
    }

    // MARK: - WKUIDelegate

    func webView(_ webView: WKWebView,
                 createWebViewWith configuration: WKWebViewConfiguration,
                 for navigationAction: WKNavigationAction,
                 windowFeatures: WKWindowFeatures) -> WKWebView? {
        if let url = WebPreviewSupport.popupURL(for: navigationAction.request.url) {
            UIApplication.shared.open(url)
        } else if let url = navigationAction.request.url,
                  url.scheme?.lowercased() == WebPreviewSupport.scheme {
            webView.load(navigationAction.request)
        }
        return nil
    }

    private func finishSession() {
        guard !cleanedUp else { return }
        cleanedUp = true
        reloadTask?.cancel()
        reloadTask = nil
        schemeHandler.cancelAll()
        webView?.stopLoading()
        try? FileManager.default.removeItem(at: fileURL.deletingLastPathComponent())
        closed()
    }
}

/// Non-deleting QuickLook wrapper presented from `WebPreviewController`'s menu
/// so the underlying temp file remains owned by `WebPreviewController`.
private final class RetainedQuickLookController: QLPreviewController, QLPreviewControllerDataSource {
    private let url: URL

    init(url: URL) {
        self.url = url
        super.init(nibName: nil, bundle: nil)
        dataSource = self
    }

    required init?(coder: NSCoder) { fatalError() }

    func numberOfPreviewItems(in controller: QLPreviewController) -> Int { 1 }

    func previewController(_ controller: QLPreviewController, previewItemAt index: Int) -> any QLPreviewItem {
        url as NSURL
    }
}
