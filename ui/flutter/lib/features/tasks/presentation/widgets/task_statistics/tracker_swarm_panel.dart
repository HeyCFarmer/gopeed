import 'package:flutter/material.dart' show Icons;
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:shadcn_flutter/shadcn_flutter.dart' as shad;

import '../../../../../core/capabilities/app_capabilities.dart';
import '../../../../../l10n/l10n.dart';
import '../../../../../shared/theme/app_palette.dart';

/// Shows how the swarm of a BitTorrent task is distributed over the trackers.
///
/// The probe asks the trackers about the info hash of the task. It is read
/// only: it never changes the client and it never announces anything on
/// behalf of the task. The result is the answer of every tracker, which
/// often knows peers that the announce list of the torrent does not mention.
class TrackerSwarmPanel extends ConsumerStatefulWidget {
  const TrackerSwarmPanel({super.key, required this.taskId});

  final String taskId;

  @override
  ConsumerState<TrackerSwarmPanel> createState() => _TrackerSwarmPanelState();
}

class _TrackerSwarmPanelState extends ConsumerState<TrackerSwarmPanel> {
  bool _loading = false;
  Map<String, dynamic>? _result;
  Map<String, dynamic>? _reachability;
  bool _checkingReachability = false;

  Future<void> _probe() async {
    if (_loading) return;
    setState(() => _loading = true);
    try {
      final result = await ref.read(gopeedServiceProvider).checkTrackerHealth('bt', taskId: widget.taskId);
      if (!mounted) return;
      setState(() => _result = result);
    } catch (_) {
      if (!mounted) return;
      setState(() => _result = null);
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  /// Checks which of the peers accept a connection. This separates a dead
  /// swarm from a network that cannot reach the swarm.
  Future<void> _checkReachability() async {
    if (_checkingReachability) return;
    setState(() => _checkingReachability = true);
    try {
      final result = await ref.read(gopeedServiceProvider).checkPeerReachability('bt', widget.taskId);
      if (!mounted) return;
      setState(() => _reachability = result);
    } catch (_) {
      if (!mounted) return;
      setState(() => _reachability = null);
    } finally {
      if (mounted) setState(() => _checkingReachability = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l10n = context.l10n;
    final result = _result;
    final trackers = (result?['trackers'] as List?)?.cast<Map<String, dynamic>>() ?? const <Map<String, dynamic>>[];
    final peers = (result?['peers'] as List?)?.cast<Map<String, dynamic>>() ?? const <Map<String, dynamic>>[];
    final reachability = _reachability;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        shad.SecondaryButton(
          onPressed: _loading ? null : () => _probe(),
          child: Text(_loading ? l10n.trackerHealthChecking : l10n.swarmDistribution),
        ),
        if (result != null) ...[
          const SizedBox(height: 12),
          Text(
            l10n.swarmSummary(
              '${(result['aliveTrackers'] as num?)?.toInt() ?? 0}',
              '${(result['uniquePeers'] as num?)?.toInt() ?? 0}',
              '${(result['probedTrackers'] as num?)?.toInt() ?? 0}',
            ),
            style: TextStyle(color: AppPalette.of(context).textSecondary, fontSize: 12),
          ),
          if (trackers.isNotEmpty) ...[
            const SizedBox(height: 8),
            for (final tracker in trackers)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 2),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Icon(
                      tracker['ok'] == true ? Icons.check_circle_outline : Icons.error_outline,
                      size: 16,
                    ),
                    const SizedBox(width: 6),
                    Expanded(
                      child: Text(
                        '${tracker['url'] ?? ''}',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(color: AppPalette.of(context).textSecondary, fontSize: 12),
                      ),
                    ),
                    if (tracker['ok'] == true)
                      Text(
                        l10n.swarmCounts(
                          '${(tracker['complete'] as num?)?.toInt() ?? 0}',
                          '${(tracker['incomplete'] as num?)?.toInt() ?? 0}',
                        ),
                        style: TextStyle(color: AppPalette.of(context).textSecondary, fontSize: 12),
                      ),
                  ],
                ),
              ),
          ],
          if (peers.isNotEmpty) ...[
            const SizedBox(height: 12),
            Text(
              l10n.swarmPeerList,
              style: TextStyle(color: AppPalette.of(context).textSecondary, fontSize: 12),
            ),
            const SizedBox(height: 4),
            for (final peer in peers)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 1),
                child: Text(
                  '${peer['ip'] ?? ''}:${peer['port'] ?? ''}  '
                  '${l10n.swarmKnownBy('${(peer['trackerNum'] as num?)?.toInt() ?? 0}')}',
                  style: TextStyle(color: AppPalette.of(context).textSecondary, fontSize: 12),
                ),
              ),
            const SizedBox(height: 8),
            shad.SecondaryButton(
              onPressed: _checkingReachability ? null : () => _checkReachability(),
              child: Text(
                _checkingReachability ? l10n.trackerHealthChecking : l10n.testPeerReachability,
              ),
            ),
            if (reachability != null) ...[
              const SizedBox(height: 8),
              Text(
                l10n.peerReachabilitySummary(
                  '${(reachability['reachable'] as num?)?.toInt() ?? 0}',
                  '${(reachability['total'] as num?)?.toInt() ?? 0}',
                ),
                style: TextStyle(color: AppPalette.of(context).textSecondary, fontSize: 12),
              ),
              for (final peer in (reachability['peers'] as List?)?.cast<Map<String, dynamic>>() ?? const [])
                Padding(
                  padding: const EdgeInsets.symmetric(vertical: 1),
                  child: Text(
                    '${peer['ip'] ?? ''}:${peer['port'] ?? ''}  '
                    '${peer['reachable'] == true ? l10n.peerReachable : l10n.peerUnreachable}',
                    style: TextStyle(
                      color: peer['reachable'] == true ? AppPalette.of(context).success : AppPalette.of(context).error,
                      fontSize: 12,
                    ),
                  ),
                ),
            ],
          ],
        ],
      ],
    );
  }
}
