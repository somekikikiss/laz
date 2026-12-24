import 'dart:io';

import 'package:flutter/material.dart';

import 'client.dart';
import 'pages.dart';
import 'store.dart';
import 'theme.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  runApp(LazApp(store: Store(Backend.forPlatform(), mobile: Platform.isAndroid)..start()));
}

class LazApp extends StatelessWidget {
  const LazApp({super.key, required this.store});
  final Store store;

  @override
  Widget build(BuildContext context) => MaterialApp(
        title: 'Laz',
        debugShowCheckedModeBanner: false,
        theme: theme(Brightness.light),
        darkTheme: theme(Brightness.dark),
        home: Shell(store: store),
      );
}
