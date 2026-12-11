"""Plan the deletes that stop a factory reader publishing anywhere.

usage: python3 factory_cleanup.py <dir> [keep-server-id [keep-event-id]]

<dir> holds the reader's answers to listServer, listResultantAction, listEvent,
listHeartBeat, listPowerUpNotification, listReaderErrorNotification and
listGPIInterruptNotification, one
<command>.xml each. Prints `command<TAB>id-parameter<TAB>id` per delete, leaves
first, because the reader refuses to delete anything still referenced. Every
server goes except keep-server-id; whatever publishes nowhere is left alone,
except that an event left armed (other than keep-event-id) gets an
`enableEvent` line, which the caller sends with enable=false.

Derived from the lists rather than from names: the factory image differs
between a CS463 and a CS203X.
"""
import re
import sys
import xml.etree.ElementTree as ET

LISTS = ('listServer', 'listResultantAction', 'listEvent', 'listHeartBeat',
         'listPowerUpNotification', 'listReaderErrorNotification', 'listGPIInterruptNotification')
# Not every firmware has these; "Invalid command" then means none, not a failure.
OPTIONAL = ('listGPIInterruptNotification',)


def _elements(xml, command):
    try:
        root = ET.fromstring(xml)
    except ET.ParseError as e:  # an empty body is the vendor app's wedge, not an empty list
        raise ValueError('%s: not XML (%s)' % (command, e))
    err = root.find('Error')
    if err is not None:
        if command in OPTIONAL and 'Invalid command' in err.get('msg', ''):
            return []
        raise ValueError('%s: %s' % (command, err.get('msg', 'error')))
    return [el for el in root.iter() if el.attrib and el.tag != 'Error']


def plan(lists, keep=None, keep_event=None):
    """lists: {command: xml}. Returns [(command, id_param, id)] in order: the deletes,
    leaves first, then an enableEvent (to be sent with enable=false) for every
    event still armed that is not keep_event."""
    el = {c: _elements(lists[c], c) for c in LISTS}
    servers = [s.get('server_id') for s in el['listServer'] if s.get('server_id') and s.get('server_id') != keep]
    doomed = set(servers)

    def uses_server(e):
        # Only an attribute that is about a server counts. Matching any value would
        # take the daemon's own action, whose transport is "MQTT", for a user of a
        # leftover factory server that happens to be called "MQTT".
        return any(v in doomed for k, v in e.attrib.items() if 'server' in k.lower())

    def named_actions(e):
        # An event names its actions in several attributes, joined by AND / OR.
        named = set()
        for k, v in e.attrib.items():
            if 'action' in k.lower():
                named.update(p.strip() for p in re.split(r'\s+(?:AND|OR)\s+', v))
        return named

    # The kept event is never deleted, and neither is an action it uses.
    kept = set()
    for e in el['listEvent']:
        if keep_event is not None and e.get('event_id') == keep_event:
            kept = named_actions(e)
    actions = [a.get('action_id') for a in el['listResultantAction']
               if a.get('action_id') and a.get('action_id') not in kept and uses_server(a)]

    out = [('delEvent', 'event_id', e.get('event_id')) for e in el['listEvent']
           if e.get('event_id') and e.get('event_id') != keep_event and named_actions(e) & set(actions)]
    out += [('delResultantAction', 'action_id', a) for a in actions]
    for command, delete, idp in (('listHeartBeat', 'delHeartBeat', 'heart_beat_id'),
                                 ('listPowerUpNotification', 'delPowerUpNotification', 'notification_id'),
                                 ('listReaderErrorNotification', 'delReaderErrorNotification', 'notification_id'),
                                 ('listGPIInterruptNotification', 'delGPIInterruptNotification', 'notification_id')):
        out += [(delete, idp, e.get(idp)) for e in el[command] if e.get(idp) and uses_server(e)]
    out += [('delServerID', 'server_id', s) for s in servers]
    gone = {i for c, _, i in out if c == 'delEvent'}
    out += [('enableEvent', 'event_id', e.get('event_id')) for e in el['listEvent']
            if e.get('enable') == 'true' and e.get('event_id') not in gone and e.get('event_id') != keep_event]
    return out


if __name__ == '__main__':
    d = sys.argv[1]
    keep = sys.argv[2] if len(sys.argv) > 2 else None
    keep_event = sys.argv[3] if len(sys.argv) > 3 else None
    try:
        steps = plan({c: open('%s/%s.xml' % (d, c)).read() for c in LISTS}, keep, keep_event)
    except ValueError as e:
        sys.exit('factory_cleanup: %s' % e)
    for step in steps:
        print('\t'.join(step))
