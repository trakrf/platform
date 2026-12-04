"""Offline tests for factory_cleanup.plan. The XML is synthetic but shaped like
the vendor's list commands (element and attribute names from a factory reader)."""
import os
import unittest

from factory_cleanup import plan


def csl(body):
    return '<?xml version="1.0"?><CSL><Command>x</Command>%s</CSL>' % body


SERVERS = csl(
    '<ServerList>'
    '<Server server_id="Demo Cloud (HTTP)" type="HTTP"/>'
    '<Server server_id="TCP Server 1" type="TCP"/>'
    '<Server server_id="UDP client" type="UDP"/>'
    '</ServerList>')
ACTIONS = csl(
    '<ResultantActionList>'
    '<resultantaction action_id="Send to Demo Cloud" server_id="Demo Cloud (HTTP)"/>'
    '<resultantaction action_id="Send UDP" udp_server="UDP client" server_id=""/>'
    '<resultantaction action_id="Pulse 2s" action="Port1:Pulse" server_id=""/>'
    '</ResultantActionList>')
EVENTS = csl(
    '<EventList>'
    '<event event_id="Default Event" resultant_action="NONE"/>'
    '<event event_id="Upload" resultant_action="Send to Demo Cloud AND Pulse 2s"/>'
    '<event event_id="Master" inventoryEnablingAction="Send UDP" resultant_action=""/>'
    '<event event_id="Light only" resultant_action="Pulse 2s"/>'
    '</EventList>')
HEARTBEATS = csl(
    '<HeartBeatList>'
    '<heartbeat heart_beat_id="ARP (Mandatory)" server_id=""/>'
    '<heartbeat heart_beat_id="Beat to cloud" server_id="Demo Cloud (HTTP)"/>'
    '</HeartBeatList>')
POWERUP = csl('<PowerUpNotificationList><notification notification_id="Power up" server_id="TCP Server 1"/></PowerUpNotificationList>')
ERRORS = csl('<ReaderErrorNotificationList><notification notification_id="antenna issue" server_id=""/></ReaderErrorNotificationList>')
GPI = csl('<GPIInterruptNotificationList><notification notification_id="GPI" gpi_port="0" server_id="Demo Cloud (HTTP)"/></GPIInterruptNotificationList>')
EMPTY = csl('')

FACTORY = dict(listServer=SERVERS, listResultantAction=ACTIONS, listEvent=EVENTS, listHeartBeat=HEARTBEATS,
               listPowerUpNotification=POWERUP, listReaderErrorNotification=ERRORS, listGPIInterruptNotification=GPI)


class PlanTest(unittest.TestCase):
    def test_publishing_chain_is_deleted_leaf_first(self):
        self.assertEqual(plan(FACTORY), [
            ('delEvent', 'event_id', 'Upload'),
            ('delEvent', 'event_id', 'Master'),
            ('delResultantAction', 'action_id', 'Send to Demo Cloud'),
            ('delResultantAction', 'action_id', 'Send UDP'),
            ('delHeartBeat', 'heart_beat_id', 'Beat to cloud'),
            ('delPowerUpNotification', 'notification_id', 'Power up'),
            # A factory CS203X refused to delete its demo server while this one named it.
            ('delGPIInterruptNotification', 'notification_id', 'GPI'),
            ('delServerID', 'server_id', 'Demo Cloud (HTTP)'),
            ('delServerID', 'server_id', 'TCP Server 1'),
            ('delServerID', 'server_id', 'UDP client'),
        ])

    def test_what_publishes_nowhere_survives(self):
        ids = [i for _, _, i in plan(FACTORY)]
        for kept in ('Default Event', 'Light only', 'Pulse 2s', 'ARP (Mandatory)', 'antenna issue'):
            self.assertNotIn(kept, ids)

    def test_a_server_named_by_any_attribute_counts_as_a_reference(self):
        # "Send UDP" names its server in udp_server, with server_id empty.
        self.assertIn(('delResultantAction', 'action_id', 'Send UDP'), plan(FACTORY))

    def test_the_golden_server_and_what_uses_it_are_kept(self):
        lists = dict(FACTORY)
        lists['listServer'] = csl('<ServerList><Server server_id="Demo Cloud (HTTP)"/><Server server_id="Ours"/></ServerList>')
        lists['listResultantAction'] = csl('<ResultantActionList><resultantaction action_id="Publish" server_id="Ours"/></ResultantActionList>')
        lists['listEvent'] = csl('<EventList><event event_id="Golden" resultant_action="Publish"/></EventList>')
        ids = [i for _, _, i in plan(lists, keep='Ours')]
        self.assertEqual(ids, ['Beat to cloud', 'GPI', 'Demo Cloud (HTTP)'])

    def test_a_factory_event_left_enabled_is_disabled_not_deleted(self):
        # A CS203X ships with its Default Event armed. Left on beside the golden
        # event, the reader has two active profiles and the daemon reads the wrong one.
        lists = dict(FACTORY, listEvent=csl(
            '<EventList>'
            '<event event_id="Default Event" enable="true" resultant_action="NONE"/>'
            '<event event_id="Golden" enable="true" resultant_action="NONE"/>'
            '<event event_id="Idle example" enable="false" resultant_action="NONE"/>'
            '</EventList>'))
        steps = plan(lists, keep_event='Golden')
        self.assertIn(('enableEvent', 'event_id', 'Default Event'), steps)
        self.assertNotIn(('enableEvent', 'event_id', 'Golden'), steps)
        self.assertNotIn(('enableEvent', 'event_id', 'Idle example'), steps)
        self.assertNotIn(('delEvent', 'event_id', 'Default Event'), steps)

    def test_a_real_cs463_gets_the_deletes_that_were_run_by_hand(self):
        # Events and actions as a CS463 listed them (the daemon's own fixtures),
        # with the four servers a factory CS463 carries. The expected lists are
        # the names the first commissioning runs deleted one by one.
        fixtures = os.path.join(os.path.dirname(os.path.abspath(__file__)),
                                '..', '..', '..', 'mqtt-rpc', 'internal', 'readerd', 'cs463', 'testdata')
        lists = {k: EMPTY for k in FACTORY}
        for command in ('listEvent', 'listResultantAction'):
            with open(os.path.join(fixtures, 'cs463-212_%s.xml' % command)) as f:
                lists[command] = f.read()
        # The reader's MQTT action pointed at a server of its own, named below.
        servers = ['Example CSL Demo Cloud Server', 'Example Free Cloud Server', 'TCP Server 1', 'TrakRF MQTT']
        lists['listServer'] = csl('<ServerList>%s</ServerList>' % ''.join('<Server server_id="%s"/>' % s for s in servers))
        # This firmware has no GPI notifications at all.
        lists['listGPIInterruptNotification'] = csl('<Error code="-101" msg="Error: Invalid command."/>')
        steps = plan(lists, keep='TrakRF mqtt-rpc MQTT Server', keep_event='TrakRF mqtt-rpc Event')
        self.assertEqual([i for c, _, i in steps if c == 'delEvent'],
                         ['Example Event Send to CSL Demo Cloud Server', 'Example TCP Send using CSV 2 Format', 'TCP461', 'MQTT'])
        self.assertEqual([i for c, _, i in steps if c == 'delResultantAction'],
                         ['Send to CSL Demo Cloud', 'Send TCP using CSV 2 Format', 'TCP461', 'test5', 'MQTT'])
        self.assertEqual([i for c, _, i in steps if c == 'delServerID'], servers)
        self.assertEqual([i for c, _, i in steps if c == 'enableEvent'], [], 'a factory CS463 has no event armed')

    def test_the_golden_chain_survives_a_server_named_like_its_transport(self):
        # The daemon's own action says transport="MQTT". A leftover factory server
        # is also called "MQTT". Only a server attribute is a reference to a server.
        lists = dict(FACTORY)
        lists['listServer'] = csl('<ServerList><Server server_id="MQTT"/><Server server_id="Ours"/></ServerList>')
        lists['listResultantAction'] = csl(
            '<ResultantActionList>'
            '<resultantaction action_id="Golden action" transport="MQTT" server_id="Ours"/>'
            '<resultantaction action_id="MQTT" transport="MQTT" server_id="MQTT"/>'
            '</ResultantActionList>')
        lists['listEvent'] = csl(
            '<EventList>'
            '<event event_id="Golden" enable="true" resultant_action="Golden action"/>'
            '<event event_id="MQTT" enable="false" resultant_action="MQTT"/>'
            '</EventList>')
        steps = plan(lists, keep='Ours', keep_event='Golden')
        ids = [i for _, _, i in steps]
        self.assertNotIn('Golden action', ids)
        self.assertNotIn('Golden', ids)
        self.assertIn(('delEvent', 'event_id', 'MQTT'), steps)
        self.assertIn(('delResultantAction', 'action_id', 'MQTT'), steps)
        self.assertIn(('delServerID', 'server_id', 'MQTT'), steps)

    def test_the_kept_event_is_never_deleted_even_if_it_uses_a_doomed_action(self):
        lists = dict(FACTORY)
        lists['listEvent'] = csl('<EventList><event event_id="Golden" enable="true" resultant_action="Send to Demo Cloud"/></EventList>')
        self.assertNotIn('Golden', [i for _, _, i in plan(lists, keep_event='Golden')])

    def test_a_cleared_reader_plans_nothing(self):
        self.assertEqual(plan({k: EMPTY for k in FACTORY}), [])

    def test_a_firmware_without_gpi_notifications_has_none(self):
        lists = dict(FACTORY, listGPIInterruptNotification=csl('<Error code="-101" msg="Error: Invalid command."/>'))
        self.assertNotIn('GPI', [i for _, _, i in plan(lists)])

    def test_an_error_reply_is_not_an_empty_list(self):
        lists = dict(FACTORY, listServer=csl('<Error code="-101" msg="Error: Invalid command."/>'))
        with self.assertRaises(ValueError):
            plan(lists)


if __name__ == '__main__':
    unittest.main()
