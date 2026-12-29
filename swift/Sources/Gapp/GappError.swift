import Foundation

/// Structured error codes matching gapp server runtimes.
public enum GappErrorCode: Hashable, Sendable {
    case validationError
    case notFound
    case alreadyExists
    case unauthenticated
    case permissionDenied
    case rateLimited
    case unavailable
    case internalError
    case unknown(String)

    public init(rawValue: String) {
        switch rawValue {
        case "VALIDATION_ERROR": self = .validationError
        case "NOT_FOUND": self = .notFound
        case "ALREADY_EXISTS": self = .alreadyExists
        case "UNAUTHENTICATED": self = .unauthenticated
        case "PERMISSION_DENIED": self = .permissionDenied
        case "RATE_LIMITED": self = .rateLimited
        case "UNAVAILABLE": self = .unavailable
        case "INTERNAL": self = .internalError
        default: self = .unknown(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .validationError: return "VALIDATION_ERROR"
        case .notFound: return "NOT_FOUND"
        case .alreadyExists: return "ALREADY_EXISTS"
        case .unauthenticated: return "UNAUTHENTICATED"
        case .permissionDenied: return "PERMISSION_DENIED"
        case .rateLimited: return "RATE_LIMITED"
        case .unavailable: return "UNAVAILABLE"
        case .internalError: return "INTERNAL"
        case .unknown(let code): return code
        }
    }
}

/// Structured RPC error decoded from non-2xx gapp server responses.
public struct GappRpcError: Error, LocalizedError, Equatable, Sendable {
    public let code: GappErrorCode
    public let message: String
    public let details: [String: String]
    public let httpStatus: Int

    public init(
        code: GappErrorCode,
        message: String,
        httpStatus: Int,
        details: [String: String] = [:]
    ) {
        self.code = code
        self.message = message
        self.httpStatus = httpStatus
        self.details = details
    }

    public var errorDescription: String? {
        message
    }

    public func `is`(_ code: GappErrorCode) -> Bool {
        self.code == code
    }
}

struct GappErrorEnvelope: Decodable {
    let code: String?
    let message: String?
    let details: [String: String]?
}
