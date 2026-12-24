import SwiftUI

/// Цвета и знак Laz. Из этого же файла scripts/icon.swift рисует иконку приложения.
enum Theme {
    static let night = Color(red: 0x14 / 255, green: 0x18 / 255, blue: 0x2B / 255)
    static let paper = Color(red: 0xF4 / 255, green: 0xF5 / 255, blue: 0xFA / 255)
    static let lemon = Color(red: 0xFF / 255, green: 0xD8 / 255, blue: 0x4D / 255)
    static let dusk = Color(red: 0x34 / 255, green: 0x3B / 255, blue: 0x5C / 255)
}

/// Буква «Л» — вход в лаз. Координаты в сетке 76×77.
struct Gate: Shape {
    func path(in rect: CGRect) -> Path {
        Path { p in
            p.move(to: CGPoint(x: 0, y: 77))
            p.addLine(to: CGPoint(x: 25, y: 7))
            p.addQuadCurve(to: CGPoint(x: 35, y: 0), control: CGPoint(x: 28, y: 0))
            p.addLine(to: CGPoint(x: 41, y: 0))
            p.addQuadCurve(to: CGPoint(x: 51, y: 7), control: CGPoint(x: 48, y: 0))
            p.addLine(to: CGPoint(x: 76, y: 77))
            p.addLine(to: CGPoint(x: 54, y: 77))
            p.addLine(to: CGPoint(x: 38, y: 28))
            p.addLine(to: CGPoint(x: 22, y: 77))
            p.closeSubpath()
        }.applying(fit(rect))
    }
}

/// Свет в проходе. Чуть шире проёма: лежит под буквой, чтобы по краям не было щели.
struct Light: Shape {
    func path(in rect: CGRect) -> Path {
        Path { p in
            p.move(to: CGPoint(x: 38, y: 24))
            p.addLine(to: CGPoint(x: 56, y: 77))
            p.addLine(to: CGPoint(x: 20, y: 77))
            p.closeSubpath()
        }.applying(fit(rect))
    }
}

private func fit(_ rect: CGRect) -> CGAffineTransform {
    let k = min(rect.width / 76, rect.height / 77)
    return CGAffineTransform(translationX: rect.midX - 38 * k, y: rect.midY - 38.5 * k).scaledBy(x: k, y: k)
}

struct Logo: View {
    var light: Color
    var body: some View {
        ZStack {
            Light().fill(light)
            Gate().fill(Theme.paper)
        }
    }
}
