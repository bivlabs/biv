import Foundation

public struct Failure: Error, CustomStringConvertible {
    public let description: String
    public init(_ message: String) { description = message }
}

public struct Permissions: Codable, Equatable, Sendable {
    public let accessibility, screen_recording: Bool
    public init(accessibility: Bool, screenRecording: Bool) {
        self.accessibility = accessibility
        self.screen_recording = screenRecording
    }
}

public struct Action: Codable, Equatable {
    public enum Kind: String, Codable { case press, set_value, focus, click, type, key, scroll }
    public let app: String
    public let action: Kind
    public let ref: String?
    public let x, y: Int?
    public let text, key: String?
    public let delta_x, delta_y: Int?
}

public enum Pane: String, Codable { case accessibility, screen_recording }

public struct HostApp: Codable, Equatable {
    public let bundle_id, name: String
    public init(bundleID: String, name: String) { bundle_id = bundleID; self.name = name }
}

public enum Refusal: String, CaseIterable { case remote_login, multiplexer, no_terminal, stop_key }

public enum DesktopChange: String, Sendable {
    case appLaunched = "app_launched"
    case focusedWindowChanged = "focused_window_changed"
}

public enum HelperOperation {
    case beginTask, endTask, list, observe(String), resolve(Action), act(Action), resolveDrag(Drag), drag(Drag), open(Pane), unknown
}

public enum Wire {
    public static let limit = 1 << 20
    public typealias Object = [String: Any]

    public static func object(_ value: some Encodable) throws -> Object {
        guard let object = try JSONSerialization.jsonObject(with: JSONEncoder().encode(value)) as? Object
        else { throw Failure("Expected an object") }
        return object
    }

    public static func encode(_ fields: Object) throws -> Data {
        var fields = fields
        fields["jsonrpc"] = "2.0"
        var data = try JSONSerialization.data(withJSONObject: fields)
        guard data.count < limit else { throw Failure("Message is too large") }
        data.append(10)
        return data
    }

    public static func decode(_ line: Data) throws -> Object {
        guard line.count <= limit, line.last == 10, !line.dropLast().contains(10),
              let object = try JSONSerialization.jsonObject(with: line) as? Object,
              object["jsonrpc"] as? String == "2.0" else { throw Failure("Invalid helper frame") }
        if object["id"] != nil && (object["id"] as? String ?? "").isEmpty {
            throw Failure("Expected a nonempty string ID")
        }
        if let method = object["method"] as? String {
            guard !method.isEmpty, !method.hasPrefix("rpc."), object["result"] == nil,
                  object["error"] == nil else { throw Failure("Invalid helper method") }
        } else {
            guard object["method"] == nil, object["id"] != nil,
                  (object["result"] != nil) != (object["error"] != nil)
            else { throw Failure("Invalid helper response") }
        }
        return object
    }

    public static func hello(_ token: String, _ permissions: Permissions, hosts: [HostApp] = [],
                             refused: Refusal? = nil) throws -> Data {
        var params: Object = ["token": token, "version": 1, "permissions": try object(permissions)]
        if !hosts.isEmpty { params["hosts"] = try hosts.map { try object($0) } }
        if let refused { params["refused"] = refused.rawValue }
        return try encode(["id": "hello", "method": "helper/hello", "params": params])
    }

    public enum Request {
        case run(HelperOperation)
        case reject(Object)
    }

    public static func request(_ frame: Object) -> Request {
        guard let operation = try? operation(frame)
        else { return .reject(["code": -32602, "message": "Invalid helper parameters"]) }
        switch operation {
        case .unknown, .resolveDrag, .drag: return .reject(["code": -32601, "message": "Unknown helper method"])
        case .beginTask, .endTask, .list, .observe, .resolve, .act, .open: return .run(operation)
        }
    }

    public static func failure(_ error: Error) -> Object {
        guard let refused = error as? ActionRefused else {
            return ["code": -32001, "message": (error as? Failure)?.description ?? "Desktop operation failed"]
        }
        return ["code": -32001, "message": refused.description,
                "data": ["kind": "refused", "refused": refused.kind.rawValue, "message": refused.line]]
    }

    public static func acknowledge(_ frame: Object) throws {
        struct Acknowledgement: Decodable { let version: Int }
        guard frame["id"] as? String == "hello", let result = frame["result"] as? Object,
              try unpack(result, Acknowledgement.self).version == 1
        else { throw Failure("Engine did not accept version 1") }
    }

    private static func unpack<T: Decodable>(_ object: Object, _ type: T.Type) throws -> T {
        try JSONDecoder().decode(type, from: JSONSerialization.data(withJSONObject: object))
    }

    public static func operation(_ frame: Object) throws -> HelperOperation {
        guard frame["id"] is String, let method = frame["method"] as? String else { throw Failure("Expected an engine request") }
        if method == "task/begin" || method == "task/end" {
            guard frame["params"] == nil || (frame["params"] as? Object)?.isEmpty == true
            else { throw Failure("Task boundaries take no parameters") }
            return method == "task/begin" ? .beginTask : .endTask
        }
        guard let params = frame["params"] as? Object else { throw Failure("Expected an engine request") }
        switch method {
        case "apps/list": return .list
        case "window/observe":
            guard let app = params["app"] as? String, !app.isEmpty else { throw Failure("Expected an app") }
            return .observe(app)
        case "target/resolve", "window/act":
            let action = try unpack(params, Action.self)
            guard !action.app.isEmpty, (action.x == nil) == (action.y == nil),
                  action.ref == nil || (action.ref != "" && action.x == nil)
            else { throw Failure("Invalid action target") }
            return method == "window/act" ? .act(action) : .resolve(action)
        case "drag/resolve", "window/drag":
            let drag = try unpack(params, Drag.self)
            guard !drag.app.isEmpty else { throw Failure("Invalid action target") }
            return method == "window/drag" ? .drag(drag) : .resolveDrag(drag)
        case "permissions/open":
            guard let value = params["pane"] as? String, let pane = Pane(rawValue: value)
            else { throw Failure("Unknown permission pane") }
            return .open(pane)
        default: return .unknown
        }
    }
}
