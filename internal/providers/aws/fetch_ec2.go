package aws

import (
	"context"
	"fmt"
        "sort"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/driftctl/driftctl/internal/model"
)

func fetchInstances(ctx context.Context, client *ec2.Client, region string, expected []model.Resource) ([]model.Resource, []error) {
	ids := make([]string, 0, len(expected))
	for _, e := range expected {
		ids = append(ids, e.CloudID)
	}
	if len(ids) == 0 {
		return nil, nil
	}

	out, err := client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{
		InstanceIds: ids,
	})
	if err != nil {
		return nil, []error{fmt.Errorf("describe instances: %w", err)}
	}

	var resources []model.Resource
	found := make(map[string]bool)

	for _, res := range out.Reservations {
		for _, inst := range res.Instances {
			id := aws.ToString(inst.InstanceId)
			found[id] = true

			sgIDs := make([]string, 0, len(inst.SecurityGroups))
			for _, sg := range inst.SecurityGroups {
				sgIDs = append(sgIDs, aws.ToString(sg.GroupId))
			}

			tags := ec2TagMap(inst.Tags)
			name := tags["Name"]
			if name == "" {
				name = id
			}

			attrs := map[string]any{
				"instance_type":          string(inst.InstanceType),
				"ami":                    aws.ToString(inst.ImageId),
				"vpc_security_group_ids": sgIDs,
				"subnet_id":              aws.ToString(inst.SubnetId),
				"monitoring":             inst.Monitoring != nil && inst.Monitoring.State == ec2types.MonitoringStateEnabled,
			}

			resources = append(resources, baseResource("aws_instance", id, name, region, attrs, tags))
		}
	}

	for _, e := range expected {
		if !found[e.CloudID] {
			// Resource not returned — will be reported as missing by drift engine
			continue
		}
	}
	return resources, nil
}


func fetchVPCs(ctx context.Context, client *ec2.Client, region string, expected []model.Resource) ([]model.Resource, []error) {
	ids := make([]string, 0, len(expected))
	for _, e := range expected {
		ids = append(ids, e.CloudID)
	}

	out, err := client.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{
		VpcIds: ids,
	})
	if err != nil {
		return nil, []error{fmt.Errorf("describe vpcs: %w", err)}
	}

	var resources []model.Resource
	var fetchErrors []error

	for _, vpc := range out.Vpcs {
		id := aws.ToString(vpc.VpcId)
		tags := ec2TagMap(vpc.Tags)
		name := tags["Name"]
		if name == "" {
			name = id
		}

		// Retrieve actual VPC DNS settings.
		dnsSupport, dnsHostnames := true, true

		dnsSupportOut, dnsSupportErr := client.DescribeVpcAttribute(
			ctx,
			&ec2.DescribeVpcAttributeInput{
				VpcId:     aws.String(id),
				Attribute: ec2types.VpcAttributeName("enableDnsSupport"),
			},
		)
		if dnsSupportErr != nil {
			fetchErrors = append(fetchErrors,
				fmt.Errorf("describe VPC DNS support %s: %w", id, dnsSupportErr))
		} else if dnsSupportOut.EnableDnsSupport != nil {
		        dnsSupport = aws.ToBool(dnsSupportOut.EnableDnsSupport.Value)
		}

		dnsHostnamesOut, dnsHostnamesErr := client.DescribeVpcAttribute(
			ctx,
			&ec2.DescribeVpcAttributeInput{
				VpcId:     aws.String(id),
				Attribute: ec2types.VpcAttributeName("enableDnsHostnames"),
			},
		)
		if dnsHostnamesErr != nil {
			fetchErrors = append(fetchErrors,
				fmt.Errorf("describe VPC DNS hostnames %s: %w", id, dnsHostnamesErr))
		} else if dnsHostnamesOut.EnableDnsHostnames != nil {
			dnsHostnames = aws.ToBool(dnsHostnamesOut.EnableDnsHostnames.Value)
		}

		attrs := map[string]any{
			"cidr_block":           aws.ToString(vpc.CidrBlock),
			"enable_dns_hostnames": dnsHostnames,
			"enable_dns_support":   dnsSupport,
			"instance_tenancy":     string(vpc.InstanceTenancy),
		}

		resources = append(resources,
			baseResource("aws_vpc", id, name, region, attrs, tags))
	}

	return resources, fetchErrors
}

func fetchSubnets(ctx context.Context, client *ec2.Client, region string, expected []model.Resource) ([]model.Resource, []error) {
	ids := make([]string, 0, len(expected))
	for _, e := range expected {
		ids = append(ids, e.CloudID)
	}
	out, err := client.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{
		SubnetIds: ids,
	})
	if err != nil {
		return nil, []error{fmt.Errorf("describe subnets: %w", err)}
	}

	var resources []model.Resource
	for _, subnet := range out.Subnets {
		id := aws.ToString(subnet.SubnetId)
		tags := ec2TagMap(subnet.Tags)
		name := tags["Name"]
		if name == "" {
			name = id
		}
		attrs := map[string]any{
			"cidr_block":              aws.ToString(subnet.CidrBlock),
			"vpc_id":                    aws.ToString(subnet.VpcId),
			"map_public_ip_on_launch":   subnet.MapPublicIpOnLaunch,
			"availability_zone":         aws.ToString(subnet.AvailabilityZone),
		}
		resources = append(resources, baseResource("aws_subnet", id, name, region, attrs, tags))
	}
	return resources, nil
}

func fetchSecurityGroups(ctx context.Context, client *ec2.Client, region string, expected []model.Resource) ([]model.Resource, []error) {
	ids := make([]string, 0, len(expected))
	for _, e := range expected {
		ids = append(ids, e.CloudID)
	}
	out, err := client.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{
		GroupIds: ids,
	})
	if err != nil {
		return nil, []error{fmt.Errorf("describe security groups: %w", err)}
	}

	var resources []model.Resource
	for _, sg := range out.SecurityGroups {
		id := aws.ToString(sg.GroupId)
		tags := ec2TagMap(sg.Tags)
		name := aws.ToString(sg.GroupName)
		attrs := map[string]any{
			"description": aws.ToString(sg.Description),
			"vpc_id":      aws.ToString(sg.VpcId),
			"ingress":     normalizeRules(sg.IpPermissions),
			"egress":      normalizeRules(sg.IpPermissionsEgress),
		}
		resources = append(resources, baseResource("aws_security_group", id, name, region, attrs, tags))
	}
	return resources, nil
}

func ec2TagMap(tags []ec2types.Tag) map[string]string {
	out := make(map[string]string)
	for _, t := range tags {
		out[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	return out
}


func normalizeRules(perms []ec2types.IpPermission) []map[string]any {
	var rules []map[string]any

	for _, p := range perms {
		rule := map[string]any{
			"protocol":          aws.ToString(p.IpProtocol),
			"from_port":         int64(aws.ToInt32(p.FromPort)),
			"to_port":           int64(aws.ToInt32(p.ToPort)),
			"cidr_blocks":       []string{},
			"ipv6_cidr_blocks": []string{},
			"prefix_list_ids":   []string{},
			"security_groups":  []string{},
			"self":              false,
		}

		var descriptions []string

		for _, r := range p.IpRanges {
			rule["cidr_blocks"] = append(
				rule["cidr_blocks"].([]string),
				aws.ToString(r.CidrIp),
			)
			if d := aws.ToString(r.Description); d != "" {
				descriptions = append(descriptions, d)
			}
		}

		for _, r := range p.Ipv6Ranges {
			rule["ipv6_cidr_blocks"] = append(
				rule["ipv6_cidr_blocks"].([]string),
				aws.ToString(r.CidrIpv6),
			)
			if d := aws.ToString(r.Description); d != "" {
				descriptions = append(descriptions, d)
			}
		}

		for _, r := range p.PrefixListIds {
			rule["prefix_list_ids"] = append(
				rule["prefix_list_ids"].([]string),
				aws.ToString(r.PrefixListId),
			)
		}

		for _, r := range p.UserIdGroupPairs {
			rule["security_groups"] = append(
				rule["security_groups"].([]string),
				aws.ToString(r.GroupId),
			)
			if d := aws.ToString(r.Description); d != "" {
				descriptions = append(descriptions, d)
			}
		}

		sort.Strings(rule["cidr_blocks"].([]string))
		sort.Strings(rule["ipv6_cidr_blocks"].([]string))
		sort.Strings(rule["prefix_list_ids"].([]string))
		sort.Strings(rule["security_groups"].([]string))

		if len(descriptions) > 0 {
			rule["description"] = descriptions[0]
		}

		rules = append(rules, rule)
	}

	return rules
}