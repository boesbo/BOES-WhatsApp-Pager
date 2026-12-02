// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "BOESWhatsAppPager",
    platforms: [.macOS(.v13)],
    products: [.executable(name: "BOESWhatsAppPager", targets: ["BOESWhatsAppPager"])],
    targets: [.executableTarget(name: "BOESWhatsAppPager")]
)
