import 'dart:math';

import 'package:flutter/material.dart';

const night = Color(0xFF14182B), paper = Color(0xFFF4F5FA), lemon = Color(0xFFFFD84D), dusk = Color(0xFF343B5C);

ThemeData theme(Brightness b) {
  final dark = b == Brightness.dark;
  final scheme = ColorScheme.fromSeed(seedColor: dusk, brightness: b).copyWith(
    primary: dark ? lemon : dusk,
    onPrimary: dark ? night : Colors.white,
    surface: dark ? const Color(0xFF1B2036) : paper,
  );
  return ThemeData(colorScheme: scheme, useMaterial3: true, visualDensity: VisualDensity.standard);
}

/// Знак Laz: буква «Л» и свет в проходе. Те же координаты, что в app/Theme.swift.
class LogoPainter extends CustomPainter {
  const LogoPainter(this.light);
  final Color light;

  @override
  void paint(Canvas canvas, Size size) {
    final k = min(size.width / 76, size.height / 77);
    canvas.translate(size.width / 2 - 38 * k, size.height / 2 - 38.5 * k);
    canvas.scale(k);
    canvas.drawPath(Path()..moveTo(38, 24)..lineTo(56, 77)..lineTo(20, 77)..close(), Paint()..color = light);
    canvas.drawPath(
        Path()
          ..moveTo(0, 77)
          ..lineTo(25, 7)
          ..quadraticBezierTo(28, 0, 35, 0)
          ..lineTo(41, 0)
          ..quadraticBezierTo(48, 0, 51, 7)
          ..lineTo(76, 77)
          ..lineTo(54, 77)
          ..lineTo(38, 28)
          ..lineTo(22, 77)
          ..close(),
        Paint()..color = paper);
  }

  @override
  bool shouldRepaint(LogoPainter old) => old.light != light;
}

/// Знак как выключатель: свет горит, когда VPN включён, и мерцает при подключении.
class PowerButton extends StatefulWidget {
  const PowerButton({super.key, required this.light, required this.waiting, required this.label, this.onTap});
  final Color light;
  final bool waiting;
  final String label;
  final VoidCallback? onTap;

  @override
  State<PowerButton> createState() => _PowerButtonState();
}

class _PowerButtonState extends State<PowerButton> with SingleTickerProviderStateMixin {
  late final _wave = AnimationController(vsync: this, duration: const Duration(milliseconds: 800));

  void _sync() {
    final move = widget.waiting && !MediaQuery.disableAnimationsOf(context);
    if (move && !_wave.isAnimating) _wave.repeat(reverse: true);
    if (!move) _wave.stop();
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _sync();
  }

  @override
  void didUpdateWidget(PowerButton old) {
    super.didUpdateWidget(old);
    _sync();
  }

  @override
  void dispose() {
    _wave.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => Semantics(
        button: true,
        label: widget.label,
        child: Tooltip(
          message: widget.label,
          excludeFromSemantics: true,
          child: Material(
            color: night,
            shape: const CircleBorder(side: BorderSide(color: dusk)),
            clipBehavior: Clip.antiAlias,
            child: InkWell(
              onTap: widget.onTap,
              child: SizedBox.square(
                dimension: 152,
                child: Center(
                  child: AnimatedBuilder(
                    animation: _wave,
                    builder: (_, __) => CustomPaint(
                      size: const Size.square(78),
                      painter: LogoPainter(widget.waiting
                          ? widget.light.withValues(alpha: _wave.isAnimating ? 0.2 + 0.8 * _wave.value : 0.5)
                          : widget.light),
                    ),
                  ),
                ),
              ),
            ),
          ),
        ),
      );
}
