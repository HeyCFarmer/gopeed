import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:shadcn_flutter/shadcn_flutter.dart' as shad;

import '../../../../../core/capabilities/app_capabilities.dart';
import '../../../../../l10n/l10n.dart';
import '../../../../../shared/theme/app_palette.dart';

/// Looks for alternative sources of a torrent.
///
/// The search endpoints are configured by the user, so nothing is queried
/// unless one is set up. The result is a list of candidates that the user
/// inspects: a different source is not necessarily the same file, so
/// nothing is downloaded automatically. Each candidate carries a match score
/// that explains why it was rated the way it was.
class AlternativeSourcePanel extends ConsumerStatefulWidget {
  const AlternativeSourcePanel({super.key, required this.taskId, this.taskName = ''});

  final String taskId;
  final String taskName;

  @override
  ConsumerState<AlternativeSourcePanel> createState() => _AlternativeSourcePanelState();
}

class _AlternativeSourcePanelState extends ConsumerState<AlternativeSourcePanel> {
  bool _loading = false;
  String? _error;
  List<Map<String, dynamic>> _candidates = const [];
  bool _searched = false;

  Future<void> _search() async {
    if (_loading) return;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final result = await ref.read(gopeedServiceProvider).searchSources('bt', widget.taskId);
      if (!mounted) return;
      setState(() {
        _candidates = (result['candidates'] as List?)?.cast<Map<String, dynamic>>() ?? const [];
        _searched = true;
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _error = error.toString();
        _searched = true;
      });
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l10n = context.l10n;
    final palette = AppPalette.of(context);

    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        shad.SecondaryButton(
          onPressed: _loading ? null : () => _search(),
          child: Text(_loading ? l10n.trackerHealthChecking : l10n.searchAlternativeSources),
        ),
        const SizedBox(height: 8),
        Text(
          l10n.sourceSearchHint,
          style: TextStyle(color: palette.textSecondary, fontSize: 12),
        ),
        if (_error != null) ...[
          const SizedBox(height: 8),
          Text(_error!, style: TextStyle(color: palette.error, fontSize: 12)),
        ],
        if (_searched && _error == null && _candidates.isEmpty)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(l10n.sourceSearchEmpty, style: TextStyle(color: palette.textSecondary, fontSize: 12)),
          ),
        for (final candidate in _candidates)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: _CandidateRow(candidate: candidate),
          ),
      ],
    );
  }
}

class _CandidateRow extends StatelessWidget {
  const _CandidateRow({required this.candidate});

  final Map<String, dynamic> candidate;

  @override
  Widget build(BuildContext context) {
    final l10n = context.l10n;
    final palette = AppPalette.of(context);
    final name = '${candidate['name'] ?? ''}';
    final score = (candidate['matchScore'] as num?)?.toInt() ?? 0;
    final seeders = (candidate['seeders'] as num?)?.toInt() ?? 0;
    final leechers = (candidate['leechers'] as num?)?.toInt() ?? 0;
    final same = candidate['sameInfoHash'] == true;
    final reasons = (candidate['matchReasons'] as List?)?.cast<String>() ?? const <String>[];

    return Container(
      padding: const EdgeInsets.all(10),
      decoration: BoxDecoration(
        border: Border.all(color: palette.border),
        borderRadius: BorderRadius.circular(6),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(name, maxLines: 2, overflow: TextOverflow.ellipsis),
          const SizedBox(height: 4),
          Text(
            '${l10n.swarmCounts('$seeders', '$leechers')}  ·  '
            '${same ? l10n.sameInfoHash : l10n.matchScore(score)}',
            style: TextStyle(color: palette.textSecondary, fontSize: 12),
          ),
          if (reasons.isNotEmpty)
            Text(
              reasons.join(' · '),
              style: TextStyle(color: palette.textSecondary, fontSize: 12),
            ),
        ],
      ),
    );
  }
}
