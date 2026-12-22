import Foundation

// How many photos the library has and when the last import was.
//
// The core's answer wins: the app opens catalog.db without the write-ahead log,
// so its own reading can miss the newest imports (PROTOCOL.md §1). The file is
// only used until the core has answered once.
struct LibraryCount {
    private(set) var photoCount = 0
    private(set) var lastImport: String?
    private var heardFromCore = false

    // Takes one poll's readings. Returns how many photos were imported since the
    // last answer from the core, or nil if none were. The first answer describes
    // the library as it already was, so it is never news.
    mutating func update(status: [String: Any]?, snapshot: CatalogSnapshot?) -> Int? {
        guard let count = status?["photo_count"] as? Int else {
            if !heardFromCore {
                photoCount = snapshot?.photoCount ?? 0
                lastImport = snapshot?.lastImport
            }
            return nil
        }
        let last = (status?["last_import"] as? String).flatMap { $0.isEmpty ? nil : $0 }
        let added = heardFromCore && last != nil && last != lastImport ? count - photoCount : 0
        photoCount = count
        lastImport = last
        heardFromCore = true
        return added > 0 ? added : nil
    }
}
