// Рисует набор картинок для иконки: icon <папка .iconset>. Собирается вместе с app/Theme.swift.
import SwiftUI

@main
struct IconMaker {
    @MainActor static func main() throws {
        let dir = URL(fileURLWithPath: CommandLine.arguments[1])
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        for size in [16, 32, 128, 256, 512] {
            for scale in [1, 2] {
                let px = CGFloat(size * scale)
                // Поля и скругление по сетке иконок macOS: плитка 824 из 1024.
                let tile = px * 824 / 1024
                let view = ZStack {
                    RoundedRectangle(cornerRadius: tile * 0.225, style: .continuous).fill(Theme.night)
                    Logo(light: Theme.lemon).frame(width: tile * 0.6, height: tile * 0.6)
                }.frame(width: tile, height: tile).frame(width: px, height: px)
                guard let image = ImageRenderer(content: view).cgImage,
                      let png = NSBitmapImageRep(cgImage: image).representation(using: .png, properties: [:])
                else { fatalError("не удалось нарисовать иконку") }
                try png.write(to: dir.appendingPathComponent("icon_\(size)x\(size)\(scale == 2 ? "@2x" : "").png"))
            }
        }
    }
}
