import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:uuid/uuid.dart';

import 'log_util.dart';
import 'package_info.dart';

/// GA4 Measurement Protocol configuration supplied by the release build.
///
/// Analytics are opt-in at build time: a build that does not define
/// `GA4_ENABLED` never sends anything, even when a measurement id and api
/// secret happen to be embedded in the binary.
class AnalyticsConfig {
  const AnalyticsConfig._();

  /// Build time opt-in. Keep this false (or omit it) for a fully offline
  /// build, and never ship the api secret together with it.
  static const enabled = bool.fromEnvironment('GA4_ENABLED', defaultValue: false);

  static const measurementId = String.fromEnvironment('GA4_MEASUREMENT_ID');
  static const apiSecret = String.fromEnvironment('GA4_API_SECRET');

  static bool get isConfigured =>
      enabled && measurementId.isNotEmpty && apiSecret.isNotEmpty;
}

/// Sends only anonymous application events. Its preference and fallback
/// client ID are persisted by the Go downloader configuration.
class Analytics {
  Analytics._();

  static final instance = Analytics._();

  late final String _clientId;
  late final int _sessionId;
  late final Dio _dio;
  bool _initialized = false;

  String get clientId => _initialized ? _clientId : '';

  /// Returns a newly generated fallback ID for the caller to persist, if any.
  Future<String?> init({String fallbackClientId = ''}) async {
    if (_initialized || !AnalyticsConfig.isConfigured) return null;
    String? generatedClientId;
    if (fallbackClientId.isNotEmpty) {
      _clientId = fallbackClientId;
    } else {
      // A random per-install identifier. Hardware or OS level identifiers are
      // never read, so the reported client id cannot be linked back to the
      // device and does not survive a reinstall.
      _clientId = const Uuid().v4();
      generatedClientId = _clientId;
    }
    _sessionId = DateTime.now().millisecondsSinceEpoch ~/ 1000;
    _dio = Dio(BaseOptions(connectTimeout: const Duration(seconds: 10), receiveTimeout: const Duration(seconds: 10)));
    _initialized = true;
    return generatedClientId;
  }

  Future<void> logAppOpen() => logEvent('app_open');

  Future<void> logEvent(String name, [Map<String, dynamic>? params]) async {
    if (!_initialized) return;
    final payload = {
      'client_id': _clientId,
      'timestamp_micros': DateTime.now().microsecondsSinceEpoch,
      'events': [
        {
          'name': name,
          'params': {
            'session_id': _sessionId.toString(),
            'engagement_time_msec': 100,
            'platform': _platformName(),
            'app_version': appVersion,
            ...?params,
          },
        },
      ],
    };
    try {
      await _dio.post(
        'https://www.google-analytics.com/mp/collect',
        queryParameters: {'measurement_id': AnalyticsConfig.measurementId, 'api_secret': AnalyticsConfig.apiSecret},
        data: payload,
      );
    } catch (error) {
      logger.w('GA4Analytics: failed to send event "$name": $error');
    }
  }

  String _platformName() {
    if (kIsWeb) return 'web';
    if (Platform.isAndroid) return 'android';
    if (Platform.isIOS) return 'ios';
    if (Platform.isMacOS) return 'macos';
    if (Platform.isWindows) return 'windows';
    if (Platform.isLinux) return 'linux';
    return 'unknown';
  }
}
